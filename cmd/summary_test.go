package cmd

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	r.unreported = 1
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
	r.unreported = 1
	r.recordHistoryFailure("history/checked", errors.New("history mismatch"))
	r.recordHistoryFailure("history/legacy", errors.New("legacy history mismatch"))
	if len(r.outcomes) != 2 || r.outcomes[0].Outcome != featureFailed ||
		r.outcomes[1].Outcome != featureFailed || r.unreported != 0 {
		t.Fatalf("unexpected history outcomes: %+v, unreported: %d", r.outcomes, r.unreported)
	}
}
