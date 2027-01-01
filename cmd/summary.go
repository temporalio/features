package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/temporalio/features/harness/go/harness"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"golang.org/x/mod/semver"
)

func (r *Runner) resetSummary() {
	r.outcomes = nil
	r.pending = nil
	r.resolvedTSVersion = ""
	r.serverVersion = ""
}

func (r *Runner) recordSkip(name, reason string) {
	r.recordOutcomes(Summary{{Name: name, Outcome: featureSkipped, Message: reason}})
}

func (r *Runner) recordOutcomes(summary Summary) {
	for _, entry := range summary {
		switch entry.Outcome {
		case FeaturePassed, featureFailed, featureSkipped:
			delete(r.pending, entry.Name)
		}
	}
	r.outcomes = append(r.outcomes, summary...)
}

func (r *Runner) recordHistoryFailure(name string, err error) {
	entry := SummaryEntry{Name: name, Outcome: featureFailed, Message: err.Error()}
	delete(r.pending, name)
	for i := range r.outcomes {
		if r.outcomes[i].Name == name {
			r.outcomes[i] = entry
			return
		}
	}
	r.outcomes = append(r.outcomes, entry)
}

func (r *Runner) collectHarnessSummary(run func(string) error) (Summary, bool, error) {
	l, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, false, err
	}
	defer l.Close()
	done := make(chan struct{})
	out := make(chan Summary, 1)
	go r.summaryServer(l, done, out)

	err = run("tcp://" + l.Addr().String())
	close(done)
	// Allow the reader to accept an already queued connection even if the
	// harness exited before its goroutine was scheduled.
	_ = l.SetDeadline(time.Now().Add(50 * time.Millisecond))
	summary, received := <-out
	return summary, received, err
}

func (r *Runner) discoverExternalServerVersion(ctx context.Context, config RunConfig) {
	tlsConfig, err := harness.LoadTLSConfig(config.ClientCertPath, config.ClientKeyPath, config.CACertPath, config.TLSServerName)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	c, err := client.DialContext(ctx, client.Options{
		HostPort: config.Server, Namespace: config.Namespace, Logger: r.log,
		ConnectionOptions: client.ConnectionOptions{TLS: tlsConfig},
	})
	if err != nil {
		return
	}
	defer c.Close()
	r.recordServerVersion(ctx, c)
}

func (r *Runner) recordServerVersion(ctx context.Context, c client.Client) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	info, err := c.WorkflowService().GetSystemInfo(ctx, &workflowservice.GetSystemInfoRequest{})
	if err == nil && info.GetServerVersion() != "" {
		r.serverVersion = info.GetServerVersion()
	}
}

func (r *Runner) sdkVersion() string {
	if r.config.Version != "" {
		return r.config.Version
	}
	if version := os.Getenv("TEMPORAL_FEATURES_SDK_VERSION"); version != "" {
		return version
	}
	if r.config.Lang == "ts" && r.resolvedTSVersion != "" {
		return r.resolvedTSVersion
	}
	if r.config.Lang == "go" && r.config.DirName == "" {
		if info, ok := debug.ReadBuildInfo(); ok {
			for _, dep := range info.Deps {
				if dep.Path == "go.temporal.io/sdk" {
					if dep.Replace != nil {
						if dep.Replace.Version != "" {
							return dep.Replace.Version
						}
						return dep.Replace.Path
					}
					return dep.Version
				}
			}
		}
	}
	return "unknown"
}

func installedTypeScriptVersion(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "node_modules", "@temporalio", "worker", "package.json"))
	if err != nil {
		return ""
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &pkg) != nil {
		return ""
	}
	return pkg.Version
}

func shellArg(arg string) string {
	if arg != "" && strings.Trim(arg, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./:=+-") == "" {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", "'\"'\"'") + "'"
}

func (r *Runner) sdkCheckout() (repo, ref string, ok bool) {
	if r.crossLanguage || (r.config.Lang != "go" && r.config.Lang != "ts") ||
		!strings.ContainsAny(r.config.Version, `/\`) {
		return "", "", false
	}
	repo = os.Getenv("TEMPORAL_FEATURES_SDK_REPO")
	ref = os.Getenv("TEMPORAL_FEATURES_SDK_REF")
	return repo, ref, repo != "" && ref != ""
}

func (r *Runner) rerunCommand(feature string) string {
	args := []string{"./temporal-features"}
	if r.crossLanguage {
		args = append(args, "run-cross-language")
		for _, lang := range r.crossLanguages {
			args = append(args, "--sdk-language", lang)
		}
		for _, lang := range slices.Sorted(maps.Keys(r.crossVersions)) {
			args = append(args, "--sdk-version", lang+"="+r.crossVersions[lang])
		}
	} else {
		args = append(args, "run", "--lang", r.config.Lang)
		if v := r.config.Version; v != "" {
			if _, _, ok := r.sdkCheckout(); ok {
				v = "/path/to/local-sdk-checkout"
			}
			args = append(args, "--version", v)
		} else if r.config.DirName != "" {
			args = append(args, "--prepared-dir", r.config.DirName)
		} else if v := r.sdkVersion(); r.config.Lang == "ts" && semver.IsValid("v"+strings.TrimPrefix(v, "v")) {
			args = append(args, "--version", v)
		}
	}
	if strings.HasPrefix(feature, "-") {
		args = append(args, "--")
	}
	args = append(args, feature)
	for i, arg := range args {
		args[i] = shellArg(arg)
	}
	return strings.Join(args, " ")
}

func (r *Runner) formatSummary(w io.Writer, markdown bool, runErr error) {
	code := func(s string) string { return s }
	plain := func(s string) string { return s }
	if markdown {
		code = func(s string) string { return "<code>" + html.EscapeString(s) + "</code>" }
		plain = func(s string) string { return html.EscapeString(s) }
		fmt.Fprint(w, "\n## Temporal feature run\n\n")
	} else {
		fmt.Fprintln(w, "\nTemporal feature run")
	}

	sdk := r.config.Lang + " " + r.sdkVersion()
	if r.config.Lang == "" {
		sdk = "unknown"
	}
	repo, ref, checkout := r.sdkCheckout()
	if checkout {
		sdk = fmt.Sprintf("%s %s @ %s", r.config.Lang, repo, ref)
	} else if r.crossLanguage {
		sdk = "cross-language"
		for _, lang := range slices.Sorted(maps.Keys(r.crossVersions)) {
			sdk += " " + lang + "=" + r.crossVersions[lang]
		}
	}
	server := r.serverVersion
	if server == "" {
		server = "version unknown"
	}
	if image := os.Getenv("TEMPORAL_SERVER_IMAGE"); image != "" {
		server += " (" + image + ")"
	}
	fmt.Fprintf(w, "- SDK: %s\n- Temporal server: %s\n", code(sdk), code(server))

	var passed int
	var failed, skipped Summary
	for _, entry := range r.outcomes {
		switch entry.Outcome {
		case FeaturePassed:
			passed++
		case featureFailed:
			failed = append(failed, entry)
		case featureSkipped:
			skipped = append(skipped, entry)
		}
	}
	fmt.Fprintf(w, "\nPassed: %d | Failed: %d | Skipped: %d", passed, len(failed), len(skipped))
	if len(r.pending) > 0 {
		fmt.Fprintf(w, " | No outcome reported: %d", len(r.pending))
	}
	fmt.Fprintln(w)
	if runErr != nil {
		fmt.Fprintf(w, "\nRun error: %s\n", code(firstLine(runErr.Error())))
	}
	for _, section := range []struct {
		title string
		items Summary
	}{{"Failed features", failed}, {"Skipped features", skipped}} {
		if len(section.items) == 0 {
			continue
		}
		if markdown {
			fmt.Fprint(w, "\n### ")
		} else {
			fmt.Fprint(w, "\n")
		}
		fmt.Fprintln(w, section.title)
		if markdown {
			fmt.Fprintln(w)
		}
		for _, entry := range section.items {
			message := firstLine(entry.Message)
			if section.title == "Skipped features" {
				message = strings.Join(strings.Fields(entry.Message), " ")
				if message == "" {
					message = "no reason reported"
				}
			}
			fmt.Fprintf(w, "- %s", code(entry.Name))
			if message != "" {
				fmt.Fprintf(w, ": %s", plain(message))
			}
			if entry.Outcome == featureFailed {
				feature, _, variant := strings.Cut(entry.Name, "#")
				if markdown {
					fmt.Fprint(w, "\n  - ")
				} else {
					fmt.Fprint(w, "\n  ")
				}
				fmt.Fprintf(w, "Rerun: %s", code(r.rerunCommand(feature)))
				var notes []string
				if checkout {
					notes = append(notes, "replace /path/to/local-sdk-checkout with the path to your SDK checkout")
				}
				if variant {
					notes = append(notes, "reruns all variants")
				}
				if r.config.Server != "" {
					notes = append(notes, "uses embedded dev server; original run used an external server")
				}
				if len(notes) > 0 {
					fmt.Fprintf(w, " (%s)", strings.Join(notes, "; "))
				}
			}
			fmt.Fprintln(w)
		}
	}
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

func (r *Runner) printSummary(runErr error) {
	r.formatSummary(os.Stdout, false, runErr)
	if path := os.Getenv("GITHUB_STEP_SUMMARY"); path != "" {
		var summary strings.Builder
		r.formatSummary(&summary, true, runErr)
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if err == nil {
			_, err = f.WriteString(summary.String())
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
		}
		if err != nil {
			r.log.Warn("Could not write GitHub Actions step summary", "Error", err)
		}
	}
}
