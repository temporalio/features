package cmd

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/temporalio/features/harness/go/cmd"
	"golang.org/x/mod/semver"
)

var featureLanguages = []string{"cs", "go", "java", "php", "py", "rb", "rs", "ts"}

// RunFeature represents a feature on disk.
type RunFeature struct {
	Dir    string
	Config cmd.RunFeatureConfig
}

type discoveredFeature struct {
	RunFeature
	languages []string
}

func featureFileLanguage(name string) string {
	lang, _ := strings.CutPrefix(name, "feature.")
	if slices.Contains(featureLanguages, lang) {
		return lang
	}
	return ""
}

func discoverFeatures(root string) ([]*discoveredFeature, error) {
	featuresDir := filepath.Join(root, "features")
	var features []*discoveredFeature
	byDir := map[string]*discoveredFeature{}
	err := filepath.WalkDir(featuresDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		lang := featureFileLanguage(entry.Name())
		if lang == "" && entry.Name() != "config.json" {
			return nil
		}
		dir := filepath.Dir(path)
		feature := byDir[dir]
		if feature == nil {
			rel, err := filepath.Rel(featuresDir, dir)
			if err != nil {
				return err
			}
			feature = &discoveredFeature{RunFeature: RunFeature{Dir: filepath.ToSlash(rel)}}
			if err := feature.Config.LoadFromDir(dir); err != nil {
				return fmt.Errorf("failed reading config for %s: %w", feature.Dir, err)
			}
			for language := range feature.Config.Applicability {
				if !slices.Contains(featureLanguages, language) {
					return fmt.Errorf("%s: unknown applicability language %q", feature.Dir, language)
				}
			}
			byDir[dir] = feature
			features = append(features, feature)
		}
		if lang != "" {
			feature.languages = append(feature.languages, lang)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	features = slices.DeleteFunc(features, func(feature *discoveredFeature) bool {
		return len(feature.languages) == 0 && !feature.Config.CrossLanguage && len(feature.Config.Applicability) == 0
	})
	slices.SortFunc(features, func(a, b *discoveredFeature) int { return strings.Compare(a.Dir, b.Dir) })
	return features, nil
}

func matchesFeature(patterns []string, dir string, files ...string) (bool, error) {
	for _, pattern := range patterns {
		pattern = strings.TrimPrefix(pattern, "features/")
		match, err := filepath.Match(pattern, dir)
		if err != nil {
			return false, fmt.Errorf("invalid pattern %q: %w", pattern, err)
		}
		if match {
			return true, nil
		}
		for _, file := range files {
			if match, _ := filepath.Match(pattern, dir+"/"+file); match {
				return true, nil
			}
		}
	}
	return len(patterns) == 0, nil
}

// GlobFeatures collects all runnable features for the configured language.
func (r *Runner) GlobFeatures(patterns []string) ([]*RunFeature, error) {
	return r.globFeatures(patterns, false)
}

func (r *Runner) GlobCrossLanguageFeatures(patterns []string) ([]*RunFeature, error) {
	return r.globFeatures(patterns, true)
}

func (r *Runner) globFeatures(patterns []string, crossLanguage bool) ([]*RunFeature, error) {
	inventory, err := discoverFeatures(r.rootDir)
	if err != nil {
		return nil, err
	}
	var features []*RunFeature
	for _, feature := range inventory {
		if feature.Config.CrossLanguage != crossLanguage {
			continue
		}
		name := "config.json"
		if !crossLanguage {
			if !slices.Contains(feature.languages, r.config.Lang) {
				continue
			}
			name = "feature." + r.config.Lang
		}
		match, err := matchesFeature(patterns, feature.Dir, name)
		if err != nil {
			return nil, err
		}
		if !match {
			continue
		}
		r.expectFeature(feature)
		version, minVersion := r.config.Version, feature.Config.Go.MinVersion
		if r.config.Lang == "go" && version != "" && minVersion != "" &&
			semver.IsValid(goReleaseVersion(version)) &&
			semver.Compare(goReleaseVersion(version), goReleaseVersion(minVersion)) < 0 {
			reason := fmt.Sprintf("Go SDK %s is below the required version %s", version, minVersion)
			r.log.Debug("Skipping feature because version too low", "Feature", feature.Dir, "Reason", reason)
			r.recordFeatureSkip(&feature.RunFeature, reason)
			continue
		}
		features = append(features, &feature.RunFeature)
	}
	return features, nil
}

func goReleaseVersion(version string) string {
	return "v" + strings.TrimPrefix(version, "v")
}
