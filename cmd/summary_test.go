package cmd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	hcmd "github.com/temporalio/features/harness/go/cmd"
)

func TestFeatureSummary(t *testing.T) {
	t.Setenv("TEMPORAL_SERVER_IMAGE", "temporaliotest/server:test")
	t.Setenv("TEMPORAL_FEATURES_SDK_VERSION", "")
	r := NewRunner(RunConfig{PrepareConfig: PrepareConfig{Lang: "go", Version: "v1.53.0"}})
	r.serverVersion = "1.31.0"
	r.outcomes = Summary{
		{Name: "activity/pass", Outcome: FeaturePassed},
		{Name: "activity/fail#disabled", Outcome: featureFailed, Message: "failure\nfull stack"},
		{Name: "activity/skip", Outcome: featureSkipped, Message: "unsupported <capability>"},
	}
	r.pending = map[string]struct{}{"activity/unreported": {}}
	for _, markdown := range []bool{false, true} {
		t.Run(fmt.Sprint("markdown=", markdown), func(t *testing.T) {
			var out strings.Builder
			r.formatSummary(&out, markdown, errors.New("harness failed\nfull logs"))
			want := []string{
				"go v1.53.0", "1.31.0 (temporaliotest/server:test)",
				"Passed: 1 | Failed: 1 | Skipped: 1 | No outcome reported: 1",
				"activity/fail#disabled", "activity/skip", "harness failed",
				"./temporal-features run --lang go --version v1.53.0 activity/fail",
				"(reruns all variants)",
			}
			if markdown {
				want = append(want, "## Temporal feature run", "### Failed features", "### Skipped features", "unsupported &lt;capability&gt;")
			} else {
				want = append(want, "unsupported <capability>")
			}
			for _, s := range want {
				if !strings.Contains(out.String(), s) {
					t.Errorf("summary missing %q:\n%s", s, out.String())
				}
			}
			if strings.Contains(out.String(), "full stack") || strings.Contains(out.String(), "full logs") {
				t.Errorf("summary contains full error logs:\n%s", out.String())
			}
		})
	}
}

func TestSDKCheckoutRerun(t *testing.T) {
	for _, tc := range []struct {
		name, lang, version, repo, ref, wantSDK, wantVersion string
	}{
		{"go checkout", "go", "/runner/sdk-go", "fork/sdk-go", "feature", "go fork/sdk-go @ feature", "/path/to/local-sdk-checkout"},
		{"ts checkout", "ts", "/runner/sdk-ts", "fork/sdk-typescript", "feature", "ts fork/sdk-typescript @ feature", "/path/to/local-sdk-checkout"},
		{"local checkout", "go", "/local/sdk-go", "", "", "go /local/sdk-go", "/local/sdk-go"},
		{"incomplete metadata", "ts", "/local/sdk-ts", "fork/sdk-typescript", "", "ts /local/sdk-ts", "/local/sdk-ts"},
		{"release", "go", "v1.53.0", "fork/sdk-go", "feature", "go v1.53.0", "v1.53.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TEMPORAL_FEATURES_SDK_REPO", tc.repo)
			t.Setenv("TEMPORAL_FEATURES_SDK_REF", tc.ref)
			r := NewRunner(RunConfig{PrepareConfig: PrepareConfig{Lang: tc.lang, Version: tc.version}})
			r.outcomes = Summary{{Name: "activity/test", Outcome: featureFailed}}
			for _, markdown := range []bool{false, true} {
				var out strings.Builder
				r.formatSummary(&out, markdown, nil)
				for _, want := range []string{tc.wantSDK, "--version " + tc.wantVersion + " activity/test"} {
					if !strings.Contains(out.String(), want) {
						t.Errorf("markdown=%v: summary missing %q:\n%s", markdown, want, out.String())
					}
				}
				if tc.version != tc.wantVersion {
					if strings.Contains(out.String(), tc.version) || !strings.Contains(out.String(), "replace /path/to/local-sdk-checkout") {
						t.Errorf("markdown=%v: expected checkout substitution instructions without runner path:\n%s", markdown, out.String())
					}
				}
			}
		})
	}
}

func TestRerunCommandExternalServer(t *testing.T) {
	t.Setenv("TEMPORAL_FEATURES_SDK_VERSION", "")
	r := NewRunner(RunConfig{
		PrepareConfig:  PrepareConfig{Lang: "rs", DirName: "program-ci-rust"},
		Server:         "localhost:7233",
		Namespace:      "default",
		ClientCertPath: "/tmp/tls files/client.pem",
		ClientKeyPath:  "/tmp/tls files/client's key.pem",
		CACertPath:     "/tmp/tls files/ca.pem",
		TLSServerName:  "temporal.example",
	})
	for _, tc := range []struct {
		name    string
		cross   bool
		feature string
		command string
		note    string
	}{
		{"standard", false, "activity/test", "run --lang rs --prepared-dir program-ci-rust", ""},
		{"cross-language", true, "activity/test", "run-cross-language", ""},
		{"variant", false, "activity/test#disabled", "run --lang rs --prepared-dir program-ci-rust", "reruns all variants; "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r.crossLanguage = tc.cross
			r.outcomes = Summary{{Name: tc.feature, Outcome: featureFailed}}
			for _, markdown := range []bool{false, true} {
				var out strings.Builder
				r.formatSummary(&out, markdown, nil)
				command := "./temporal-features " + tc.command + " activity/test"
				if markdown {
					command = "<code>" + command + "</code>"
				}
				want := "Rerun: " + command + " (" + tc.note + "uses embedded dev server; original run used an external server)\n"
				if !strings.Contains(out.String(), want) {
					t.Errorf("markdown=%v: summary missing %q:\n%s", markdown, want, out.String())
				}
				for _, flag := range []string{"--server", "--namespace", "--client-cert-path", "--client-key-path", "--ca-cert-path", "--tls-server-name"} {
					if strings.Contains(out.String(), flag) {
						t.Errorf("markdown=%v: summary includes external server flag %q", markdown, flag)
					}
				}
			}
		})
	}
}

func TestTypeScriptRerunPreservesPreparedDir(t *testing.T) {
	t.Setenv("TEMPORAL_FEATURES_SDK_VERSION", "")
	r := NewRunner(RunConfig{PrepareConfig: PrepareConfig{Lang: "ts", DirName: "local-program"}})
	r.resolvedTSVersion = "1.26.0"
	want := "./temporal-features run --lang ts --prepared-dir local-program activity/test"
	if got := r.rerunCommand("activity/test"); got != want {
		t.Fatalf("rerun command = %q, want %q", got, want)
	}
}

func TestTypeScriptSummaryVersionSurvivesCleanup(t *testing.T) {
	t.Setenv("TEMPORAL_FEATURES_SDK_VERSION", "")
	r := NewRunner(RunConfig{PrepareConfig: PrepareConfig{Lang: "ts"}})
	dir := t.TempDir()
	r.program = preparedCrossLanguageProgram{dir: dir}
	pkg := filepath.Join(dir, "node_modules", "@temporalio", "worker", "package.json")
	if err := os.MkdirAll(filepath.Dir(pkg), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pkg, []byte(`{"version":"1.26.0"}`), 0600); err != nil {
		t.Fatal(err)
	}
	// The stub program fails to start, but the resolved version is still needed.
	if err := r.RunTypeScriptExternal(context.Background(), &hcmd.Run{}); err == nil {
		t.Fatal("expected stub program to fail")
	}
	r.destroyTempDir()
	if got := r.sdkVersion(); got != "1.26.0" {
		t.Fatalf("SDK version after cleanup = %q", got)
	}
	want := "./temporal-features run --lang ts --version 1.26.0 activity/test"
	if got := r.rerunCommand("activity/test"); got != want {
		t.Fatalf("rerun command = %q, want %q", got, want)
	}
	if got := installedTypeScriptVersion(dir); got != "" {
		t.Fatalf("SDK version from removed directory = %q", got)
	}
}

func TestFeatureSummaryCrossLanguage(t *testing.T) {
	r := NewRunner(RunConfig{})
	r.crossLanguage = true
	r.crossLanguages = []string{"go"}
	r.crossVersions = map[string]string{"go": "v1.53.0", "ts": "/tmp/SDK's copy"}
	r.outcomes = Summary{{Name: "tracing/encoded_headers", Outcome: featureFailed}}
	for _, markdown := range []bool{false, true} {
		var out strings.Builder
		r.formatSummary(&out, markdown, nil)
		want := `./temporal-features run-cross-language --sdk-language go --sdk-version go=v1.53.0 --sdk-version 'ts=/tmp/SDK'"'"'s copy' tracing/encoded_headers`
		if markdown {
			want = strings.ReplaceAll(strings.ReplaceAll(want, "'", "&#39;"), "\"", "&#34;")
		}
		if !strings.Contains(out.String(), want) {
			t.Errorf("cross-language rerun missing %q:\n%s", want, out.String())
		}
	}
}

func TestFeatureSummaryAppendsMarkdown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "summary.md")
	if err := os.WriteFile(path, []byte("Existing summary\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_STEP_SUMMARY", path)
	r := NewRunner(RunConfig{PrepareConfig: PrepareConfig{Lang: "go", Version: "v1.53.0"}})
	r.printSummary(nil)
	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(out), "Existing summary\n\n## Temporal feature run\n") ||
		!strings.Contains(string(out), "Passed: 0 | Failed: 0 | Skipped: 0") {
		t.Fatalf("unexpected step summary:\n%s", out)
	}
	t.Setenv("GITHUB_STEP_SUMMARY", filepath.Dir(path))
	r.printSummary(nil)
}

func TestCollectHarnessSummaryOnFailure(t *testing.T) {
	r := NewRunner(RunConfig{})
	harnessErr := errors.New("harness exited 1")
	summary, received, err := r.collectHarnessSummary(func(uri string) error {
		conn, err := net.Dial("tcp", strings.TrimPrefix(uri, "tcp://"))
		if err != nil {
			return err
		}
		defer conn.Close()
		_, err = fmt.Fprint(conn, "{\"name\":\"first\",\"outcome\":\"PASSED\"}\n"+
			"invalid JSON\n{\"name\":\"second\",\"outcome\":\"FAILED\",\"message\":\"boom\"}")
		if err != nil {
			return err
		}
		return harnessErr
	})
	if !errors.Is(err, harnessErr) || !received || len(summary) != 2 ||
		summary[0].Outcome != FeaturePassed ||
		summary[1] != (SummaryEntry{Name: "second", Outcome: featureFailed, Message: "boom"}) {
		t.Fatalf("collected (%+v, %v, %v)", summary, received, err)
	}
	if summary, received, err := r.collectHarnessSummary(func(string) error {
		return harnessErr
	}); len(summary) != 0 || received || !errors.Is(err, harnessErr) {
		t.Fatalf("collected without connection (%+v, %v, %v)", summary, received, err)
	}
}

func TestHistoryFailureReplacesOutcome(t *testing.T) {
	r := NewRunner(RunConfig{})
	r.outcomes = Summary{{Name: "history/checked", Outcome: FeaturePassed}}
	r.pending = map[string]struct{}{"history/legacy": {}, "history/skip": {}}
	r.recordHistoryFailure("history/checked", errors.New("history mismatch"))
	r.recordHistoryFailure("history/legacy", errors.New("legacy history mismatch"))
	r.recordSkip("history/skip", "skipped before harness")
	if len(r.outcomes) != 3 || r.outcomes[0].Outcome != featureFailed ||
		r.outcomes[1].Outcome != featureFailed || r.outcomes[2].Outcome != featureSkipped || len(r.pending) != 0 {
		t.Fatalf("unexpected history outcomes: %+v, pending: %v", r.outcomes, r.pending)
	}
}
