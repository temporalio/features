package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	hcmd "github.com/temporalio/features/harness/go/cmd"
)

func TestReportKeepsObservedOutcomesAndMissingReports(t *testing.T) {
	runner := NewRunner(RunConfig{PrepareConfig: PrepareConfig{Lang: "go", Version: "1.53.0"}})
	runner.report = &runReport{byName: map[string]*featureResult{}}
	var features []hcmd.RunFeature
	for _, dir := range []string{"pass", "fail", "skip", "legacy", "not-run"} {
		config := hcmd.RunFeatureConfig{RunVariants: []hcmd.RunVariantConfig{{Name: "enabled"}}}
		runner.expectFeature(&discoveredFeature{RunFeature: RunFeature{Dir: dir, Config: config}})
		features = append(features, hcmd.RunFeature{Dir: dir, VariantName: "enabled"})
	}

	runner.recordHarnessSummary(features[:3], Summary{
		{Name: "pass#enabled", Outcome: "PASSED"},
		{Name: "fail#enabled", Outcome: "FAILED", Message: "unexpected history"},
		{Name: "skip#enabled", Outcome: "SKIPPED", Message: "capability unavailable"},
	})
	runner.recordHarnessSummary(features[3:4], nil)

	path := filepath.Join(t.TempDir(), "outcomes.json")
	if err := runner.report.write(path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var report runReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	want := []struct{ outcome, reason string }{
		{"PASSED", ""},
		{"FAILED", "unexpected history"},
		{"SKIPPED", "capability unavailable"},
		{"MISSING_REPORT", "harness did not report an outcome"},
		{"MISSING_REPORT", "feature did not reach the harness"},
	}
	if len(report.Results) != len(want) {
		t.Fatalf("got %d results, want %d", len(report.Results), len(want))
	}
	for i, result := range report.Results {
		if result.Outcome != want[i].outcome || result.Reason != want[i].reason {
			t.Errorf("%s: got %+v, want %+v", result.Feature, result, want[i])
		}
		if result.Variant != "enabled" || result.SDKVersions["go"] != "1.53.0" {
			t.Errorf("%s: missing run details: %+v", result.Feature, result)
		}
	}
	if command := report.Results[1].RerunCommand; !strings.Contains(command, "'--version' '1.53.0' '--' 'fail'") {
		t.Errorf("unexpected rerun command: %q", command)
	}
}
