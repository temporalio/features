package cmd

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInventoryIncludesMissingImplementationsAndVariants(t *testing.T) {
	root := t.TempDir()
	for path, contents := range map[string]string{
		"sample/config.json": `{
			"go":{"minVersion":"v1.50.0"},
			"runVariants":[{"name":"enabled","dynamicConfig":{"test.flag":true}}],
			"applicability":{
				"java":{"status":"applicable","reason":"Contract applies to Java"},
				"rs":{"status":"not_applicable","reason":"Contract excludes Rust"}
			}
		}`,
		"sample/feature.go": "",
		"cross/config.json": `{"crossLanguage":true}`,
		"cross/feature.ts":  "",
		"other/example.go":  "",
	} {
		path = filepath.Join(root, "features", path)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	features, err := discoverFeatures(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		pattern, language, variant, applicability string
		implemented, cross                        bool
	}{
		{"features/sample/feature.go", "go", "enabled", "applicable", true, false},
		{"sample", "java", "enabled", "applicable", false, false},
		{"sample", "py", "enabled", "unknown", false, false},
		{"sample", "rs", "enabled", "not_applicable", false, false},
		{"cross/config.json", "ts", "", "applicable", true, true},
	} {
		rows, err := listFeatures(features, []string{test.pattern}, test.language)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 {
			t.Fatalf("%s (%s): got %d rows", test.pattern, test.language, len(rows))
		}
		row := rows[0]
		if row.Variant != test.variant || row.Applicability != test.applicability ||
			row.Implemented != test.implemented || row.CrossLanguage != test.cross {
			t.Fatalf("unexpected row: %+v", row)
		}
		if test.variant != "" && row.Requirements.DynamicConfig["test.flag"] != true {
			t.Fatalf("missing variant requirements: %+v", row)
		}
		if test.language == "go" && row.Requirements.MinimumSDKVersion != "v1.50.0" {
			t.Fatalf("missing SDK requirement: %+v", row)
		}
	}
	runner := NewRunner(RunConfig{PrepareConfig: PrepareConfig{Lang: "go", Version: "1.49.0"}})
	runner.rootDir = root
	runs, err := runner.GlobFeatures(nil)
	if err != nil || len(runs) != 0 {
		t.Fatalf("old Go release matched: %v, %v", runs, err)
	}
}
