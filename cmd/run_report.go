package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"time"

	hcmd "github.com/temporalio/features/harness/go/cmd"
	"github.com/temporalio/features/harness/go/harness"
	"github.com/urfave/cli/v2"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
)

const missingReport = "MISSING_REPORT"

type runReport struct {
	FeatureRevision string           `json:"featureRevision"`
	Results         []*featureResult `json:"results"`
	Error           string           `json:"error,omitempty"`
	RerunCommand    string           `json:"rerunCommand,omitempty"`
	byName          map[string]*featureResult
}

type featureResult struct {
	Feature       string            `json:"feature"`
	Variant       string            `json:"variant"`
	SDKVersions   map[string]string `json:"sdkVersions"`
	ServerVersion string            `json:"serverVersion"`
	Outcome       string            `json:"outcome"`
	Reason        string            `json:"reason,omitempty"`
	RerunCommand  string            `json:"rerunCommand,omitempty"`
}

func reportFlag() cli.Flag {
	return &cli.StringFlag{
		Name: "report", Usage: "Write observed feature outcomes to this JSON file",
		EnvVars: []string{"FEATURES_REPORT_PATH"},
	}
}

func (r *Runner) withRunReport(ctx *cli.Context, run func() error) error {
	path := ctx.String("report")
	if path == "" {
		return run()
	}
	r.report = &runReport{Results: []*featureResult{}, byName: map[string]*featureResult{}}
	r.report.FeatureRevision = featureRevision(ctx.Context, r.rootDir)
	err := run()
	if err != nil {
		r.report.Error = err.Error()
		r.report.RerunCommand = r.rerunCommand(ctx.Args().Slice())
	}
	return errors.Join(err, r.report.write(path))
}

func featureRevision(ctx context.Context, root string) string {
	rev, err := exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "HEAD").Output()
	if err == nil {
		return strings.TrimSpace(string(rev))
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" {
				return setting.Value
			}
		}
	}
	return ""
}

func (report *runReport) write(path string) error {
	out, err := os.CreateTemp(filepath.Dir(path), ".feature-report-*")
	if err != nil {
		return fmt.Errorf("create feature report: %w", err)
	}
	defer os.Remove(out.Name())
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	if err := errors.Join(encoder.Encode(report), out.Close()); err != nil {
		return fmt.Errorf("write feature report: %w", err)
	}
	if err := os.Rename(out.Name(), path); err != nil {
		return fmt.Errorf("publish feature report: %w", err)
	}
	return nil
}

func (r *Runner) expectFeature(feature *discoveredFeature) {
	if r.report == nil {
		return
	}
	versions := map[string]string{}
	if r.crossLanguage {
		for _, lang := range feature.languages {
			if len(r.crossLanguages) == 0 || slices.Contains(r.crossLanguages, lang) {
				versions[lang] = r.crossVersions[lang]
			}
		}
	} else {
		version := os.Getenv("FEATURES_REPORT_SDK_VERSION")
		if version == "" {
			version = r.config.Version
		}
		if version == "" && r.config.Lang == "go" && r.config.DirName == "" {
			version = harness.SDKVersion
		}
		versions[r.config.Lang] = version
	}
	for _, variant := range featureVariants(feature.Config) {
		run := hcmd.RunFeature{Dir: feature.Dir, VariantName: variant.Name}
		result := &featureResult{
			Feature: feature.Dir, Variant: variant.Name, SDKVersions: versions,
			Outcome: missingReport, Reason: "feature did not reach the harness",
		}
		r.report.Results = append(r.report.Results, result)
		r.report.byName[run.SummaryName()] = result
	}
}

func (r *Runner) recordFeatureSkip(feature *RunFeature, reason string) {
	if r.report == nil {
		return
	}
	for _, variant := range featureVariants(feature.Config) {
		run := hcmd.RunFeature{Dir: feature.Dir, VariantName: variant.Name}
		r.recordOutcome(run.SummaryName(), "SKIPPED", reason)
	}
}

func (r *Runner) recordOutcome(name, outcome, reason string) {
	if r.report == nil {
		return
	}
	result := r.report.byName[name]
	if result == nil {
		return
	}
	switch outcome {
	case "SKIPPED":
		if reason == "" {
			reason = "harness did not provide a skip reason"
		}
	case "FAILED":
		result.RerunCommand = r.rerunCommand([]string{result.Feature})
	case FeaturePassed, missingReport:
	default:
		return
	}
	result.Outcome, result.Reason = outcome, reason
}

func (r *Runner) recordSummary(summary Summary) {
	for _, entry := range summary {
		r.recordOutcome(entry.Name, entry.Outcome, entry.Message)
	}
}

func (r *Runner) recordHarnessSummary(features []hcmd.RunFeature, summary Summary) {
	if r.report == nil {
		return
	}
	for _, feature := range features {
		r.recordOutcome(feature.SummaryName(), missingReport, "harness did not report an outcome")
	}
	r.recordSummary(summary)
}

func (r *Runner) recordServerVersion(ctx context.Context, config RunConfig, features []hcmd.RunFeature) {
	if r.report == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tls, err := harness.LoadTLSConfig(config.ClientCertPath, config.ClientKeyPath, config.CACertPath, config.TLSServerName)
	if err != nil {
		return
	}
	cl, err := client.DialContext(ctx, client.Options{
		HostPort: config.Server, Namespace: config.Namespace,
		ConnectionOptions: client.ConnectionOptions{TLS: tls},
	})
	if err != nil {
		return
	}
	defer cl.Close()
	info, err := cl.WorkflowService().GetSystemInfo(ctx, &workflowservice.GetSystemInfoRequest{})
	if err != nil {
		return
	}
	for _, feature := range features {
		if result := r.report.byName[feature.SummaryName()]; result != nil {
			result.ServerVersion = info.GetServerVersion()
		}
	}
}

func (r *Runner) rerunCommand(patterns []string) string {
	args := []string{}
	config := r.config
	if r.crossLanguage {
		args = append(args, "run-cross-language")
		for _, lang := range r.crossLanguages {
			args = append(args, "--sdk-language", lang)
		}
		var selections []string
		for lang, version := range r.crossVersions {
			selections = append(selections, lang+"="+version)
		}
		sort.Strings(selections)
		for _, selection := range selections {
			args = append(args, "--sdk-version", selection)
		}
	} else {
		args = append(args, "run", "--lang", config.Lang)
		if config.DisableHistoryCheck {
			args = append(args, "--no-history-check")
		}
		if config.GenerateHistory {
			args = append(args, "--generate-history")
		}
	}
	for _, flag := range [][2]string{
		{"--version", config.Version}, {"--prepared-dir", config.DirName},
		{"--server", config.Server}, {"--namespace", config.Namespace},
		{"--client-cert-path", config.ClientCertPath}, {"--client-key-path", config.ClientKeyPath},
		{"--ca-cert-path", config.CACertPath}, {"--tls-server-name", config.TLSServerName},
	} {
		if flag[1] != "" {
			args = append(args, flag[:]...)
		}
	}
	if len(patterns) > 0 {
		args = append(args, "--")
		args = append(args, patterns...)
	}
	for i, arg := range args {
		args[i] = "'" + strings.ReplaceAll(arg, "'", "'\"'\"'") + "'"
	}
	return "go run . " + strings.Join(args, " ")
}
