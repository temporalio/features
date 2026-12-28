package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/temporalio/features/harness/go/harness"
	"github.com/urfave/cli/v2"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/log"
	"go.uber.org/zap"
)

const (
	FeaturePassed  = "PASSED"
	FeatureFailed  = "FAILED"
	FeatureSkipped = "SKIPPED"
)

func runCmd() *cli.Command {
	var config RunConfig
	return &cli.Command{
		Name:  "run",
		Usage: "run a test or set of tests for Go",
		Flags: config.flags(),
		Action: func(ctx *cli.Context) error {
			if config.Role != "" && config.Role != "client" && config.Role != "worker" {
				return fmt.Errorf("role must be client or worker")
			}
			var run Run
			if err := run.FromArgs(ctx.Args().Slice()); err != nil {
				return err
			}
			return NewRunner(config).Run(ctx.Context, &run)
		},
	}
}

// Run represents a full set of features to run.
type Run struct {
	Features []RunFeature
}

// ToArgs converts this to a fixed string set of arguments.
func (r *Run) ToArgs() []string {
	ret := make([]string, len(r.Features))
	for i, feature := range r.Features {
		ret[i] = feature.Dir + ":" + feature.TaskQueue
		if feature.NexusEndpoint != "" {
			ret[i] += ":" + feature.NexusEndpoint
		}
	}
	return ret
}

// FromArgs converts the given arguments to features to run.
func (r *Run) FromArgs(args []string) error {
	for _, arg := range args {
		feature, err := parseRunFeature(arg)
		if err != nil {
			return fmt.Errorf("parsing argument %q: %w", arg, err)
		}
		r.Features = append(r.Features, feature)
	}
	return nil
}

func parseRunFeature(arg string) (RunFeature, error) {
	pieces := strings.SplitN(arg, ":", 3)
	if len(pieces) < 2 {
		return RunFeature{}, fmt.Errorf("missing task queue")
	}
	feature := RunFeature{Dir: pieces[0], TaskQueue: pieces[1]}
	if len(pieces) == 3 {
		feature.NexusEndpoint = pieces[2]
	}
	return feature, nil
}

// RunFeature is a feature to run.
type RunFeature struct {
	Dir       string
	TaskQueue string
	// NexusEndpoint is the pre-created Nexus endpoint name targeting this feature's namespace
	// and task queue. The top-level runner sets it when the feature requests an endpoint.
	NexusEndpoint string
	Config        RunFeatureConfig
	VariantName   string
}

func (r RunFeature) SummaryName() string {
	if r.VariantName == "" {
		return r.Dir
	}
	return r.Dir + "#" + r.VariantName
}

// RunFeatureConfig is config from config.json.
type RunFeatureConfig struct {
	RequiredDynamicConfig    map[string]any                  `json:"requiredDynamicConfig"`
	Contract                 string                          `json:"contract"`
	Applicability            map[string]FeatureApplicability `json:"applicability"`
	CrossLanguage            bool                            `json:"crossLanguage"`
	NoWorkflow               bool                            `json:"noWorkflow"`
	NeedsNexusEndpoint       bool                            `json:"needsNexusEndpoint"`
	Go                       RunFeatureConfigGo              `json:"go"`
	ExpectUnauthedProxyCount int                             `json:"expectUnauthedProxyCount"`
	ExpectAuthedProxyCount   int                             `json:"expectAuthedProxyCount"`
	RunVariants              []RunVariantConfig              `json:"runVariants"`
}

// FeatureApplicability declares whether a contract applies to an SDK.
type FeatureApplicability struct {
	Status string `json:"status"`
	Reason string `json:"reason"`
}

// RunVariantConfig describes one named way to run a feature. Variants are
// expanded by the top-level runner, not by language harnesses directly.
type RunVariantConfig struct {
	// Name is included in logs and summary output as feature/path#name.
	Name string `json:"name"`
	// DynamicConfig is merged over the default dynamic config when starting the
	// embedded dev server for this variant.
	DynamicConfig map[string]any `json:"dynamicConfig"`
	// ExpectNamespaceCapabilities asserts namespace capability values after the
	// variant's server has started and before the feature runs. Keys must match
	// DescribeNamespace capability field names.
	ExpectNamespaceCapabilities map[string]bool `json:"expectNamespaceCapabilities"`
}

// RunFeatureConfigGo is go-specific configuration in the JSON file.
type RunFeatureConfigGo struct {
	MinVersion string `json:"minVersion"`
}

// RunConfig is configuration for NewRunner.
type RunConfig struct {
	Role           string
	Server         string
	Namespace      string
	ClientCertPath string
	ClientKeyPath  string
	CACertPath     string
	SummaryURI     string
	HTTPProxyURL   string
	TLSServerName  string
}

func (r *RunConfig) flags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{
			Name: "role", Destination: &r.Role,
		},
		&cli.StringFlag{
			Name:        "server",
			Usage:       "The host:port of the server (default is to create ephemeral in-memory server)",
			Destination: &r.Server,
		},
		&cli.StringFlag{
			Name:        "namespace",
			Usage:       "The namespace to use (default is random)",
			Destination: &r.Namespace,
		},
		&cli.StringFlag{
			Name:        "client-cert-path",
			Usage:       "Path of TLS client cert to use (optional)",
			Destination: &r.ClientCertPath,
		},
		&cli.StringFlag{
			Name:        "client-key-path",
			Usage:       "Path of TLS client key to use (optional)",
			Destination: &r.ClientKeyPath,
		},
		&cli.StringFlag{
			Name:        "ca-cert-path",
			Usage:       "Path of CA cert to use for server verification (optional)",
			Destination: &r.CACertPath,
		},
		&cli.StringFlag{
			Name:        "summary-uri",
			Usage:       "where to stream the test summary JSONL",
			Destination: &r.SummaryURI,
		},
		&cli.StringFlag{
			Name:        "http-proxy-url",
			Usage:       "URL for an HTTP CONNECT proxy to the server",
			Destination: &r.HTTPProxyURL,
		},
		&cli.StringFlag{
			Name:        "tls-server-name",
			Usage:       "TLS server name to use for verification (optional)",
			Destination: &r.TLSServerName,
		},
	}
}

// Runner is a runner that can run Go features.
type Runner struct {
	log    log.Logger
	config RunConfig
}

// NewRunner creates a new runner from the given config.
func NewRunner(config RunConfig) *Runner {
	logConfig := zap.NewDevelopmentConfig()
	logConfig.Level = zap.NewAtomicLevelAt(zap.WarnLevel)
	logger, err := logConfig.Build(zap.AddCaller(), zap.AddCallerSkip(1))
	if err != nil {
		panic(err)
	}
	return &Runner{
		log:    harness.NewZapLogger(logger.Sugar()),
		config: config,
	}
}

func openSummary(uri string) (io.WriteCloser, error) {
	url, err := url.Parse(uri)
	if err != nil {
		return nil, err
	}
	switch url.Scheme {
	case "tcp":
		return net.Dial("tcp", url.Host)
	case "file":
		return os.OpenFile(url.Path, os.O_WRONLY|os.O_CREATE, 0755)
	default:
		return nil, fmt.Errorf("unsupported summary scheme: %q", url.Scheme)
	}
}

// Run runs all the given features.
func (r *Runner) Run(ctx context.Context, run *Run) error {
	// Run the features
	// TODO(cretz): Concurrent with log capturing
	if len(run.Features) == 0 {
		return fmt.Errorf("no features to run")
	}
	var summary io.WriteCloser
	if r.config.Role == "" {
		var err error
		summary, err = openSummary(r.config.SummaryURI)
		if err != nil {
			return err
		}
		defer summary.Close()
	}
	var failureCount int
	failureSummary := ""
	allFeatures := harness.RegisteredFeatures()
	for _, runFeature := range run.Features {
		// Find the feature
		var feature *harness.PreparedFeature
		for _, maybeFeature := range allFeatures {
			if maybeFeature.Dir == runFeature.Dir {
				feature = maybeFeature
				break
			}
		}
		if feature == nil {
			return fmt.Errorf("feature %v not found, did you add it to features.go?", runFeature.Dir)
		}
		err := func() error {
			sumEntry := struct {
				Name    string `json:"name"`
				Outcome string `json:"outcome"`
				Message string `json:"message"`
			}{
				Name:    runFeature.SummaryName(),
				Outcome: FeaturePassed,
			}
			defer func() {
				if summary != nil {
					bytes, _ := json.Marshal(sumEntry)
					fmt.Fprintln(summary, string(bytes))
				}
			}()

			if feature.SkipReason != "" {
				sumEntry.Outcome = FeatureSkipped
				sumEntry.Message = feature.SkipReason
				r.log.Warn("Skipping feature", "Feature", feature.Dir, "Reason", feature.SkipReason)
				return nil
			}

			if feature.StartWorkflowOptionsMutator == nil {
				feature.StartWorkflowOptionsMutator = func(opts *client.StartWorkflowOptions) {}
			}

			runnerConfig := harness.RunnerConfig{
				Role:           r.config.Role,
				ServerHostPort: r.config.Server,
				Namespace:      r.config.Namespace,
				ClientCertPath: r.config.ClientCertPath,
				ClientKeyPath:  r.config.ClientKeyPath,
				CACertPath:     r.config.CACertPath,
				TaskQueue:      runFeature.TaskQueue,
				NexusEndpoint:  runFeature.NexusEndpoint,
				Log:            r.log,
				HTTPProxyURL:   r.config.HTTPProxyURL,
				TLSServerName:  r.config.TLSServerName,
			}
			if runFeature.VariantName != "" {
				r.log.Info("Running feature variant", "Feature", feature.Dir, "Variant", runFeature.VariantName)
			}

			err := r.runFeature(ctx, runnerConfig, feature)

			if skip, reason := harness.IsSkipError(err); skip {
				sumEntry.Outcome = FeatureSkipped
				sumEntry.Message = reason
				r.log.Warn("Skipping feature", "Feature", feature.Dir, "Reason", reason)
				return nil
			}
			if err != nil {
				sumEntry.Outcome = FeatureFailed
				sumEntry.Message = err.Error()
				failureCount++
				r.log.Error("Feature failed", "Feature", feature.Dir, "error", err)
				failureSummary += fmt.Sprintf("Feature %v failed: %v\n", feature.Dir, err)
			}
			return nil
		}()
		if err != nil {
			return err
		}
	}
	if failureCount > 0 {
		return fmt.Errorf("%v failure(s) reported:\n%s", failureCount, failureSummary)
	}
	r.log.Info("All features passed")
	return nil
}

func (r *Runner) runFeature(
	ctx context.Context,
	config harness.RunnerConfig,
	feature *harness.PreparedFeature,
) error {
	// Create runner
	runner, err := harness.NewRunner(config, feature)
	if err != nil {
		return fmt.Errorf("failed starting runner: %w", err)
	}
	defer runner.Close()

	// Run
	return runner.Run(ctx)
}

// LoadFromDir loads the config.json from the directory if present and
// unmarshals into the config.
func (r *RunFeatureConfig) LoadFromDir(dir string) error {
	b, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		// We're ok w/ it not existing
		if os.IsNotExist(err) {
			err = nil
		}
	} else {
		err = json.Unmarshal(b, r)
	}
	if err != nil {
		return err
	}
	return r.Validate()
}

func (r *RunFeatureConfig) Validate() error {
	for lang, declaration := range r.Applicability {
		if declaration.Status != "applicable" && declaration.Status != "not_applicable" {
			return fmt.Errorf("invalid applicability status %q for %s", declaration.Status, lang)
		}
		if strings.TrimSpace(declaration.Reason) == "" {
			return fmt.Errorf("applicability declaration for %s requires a reason", lang)
		}
	}
	seen := make(map[string]struct{}, len(r.RunVariants))
	for _, variant := range r.RunVariants {
		if variant.Name == "" {
			return fmt.Errorf("runVariants entries must have a non-empty name")
		}
		if _, ok := seen[variant.Name]; ok {
			return fmt.Errorf("duplicate run variant name %q", variant.Name)
		}
		seen[variant.Name] = struct{}{}
	}
	return nil
}
