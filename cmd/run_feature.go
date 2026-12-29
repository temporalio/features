package cmd

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/temporalio/features/harness/go/cmd"
	"golang.org/x/mod/semver"
)

// RunFeature represents a feature on disk.
type RunFeature struct {
	Dir    string
	Config cmd.RunFeatureConfig
}

// GlobFeatures collects all features for this runner using the given patterns
// or all features if no patterns given.
func (r *Runner) GlobFeatures(patterns []string) ([]*RunFeature, error) {
	return r.globFeatures(patterns, false)
}

func (r *Runner) GlobCrossLanguageFeatures(patterns []string) ([]*RunFeature, error) {
	return r.globFeatures(patterns, true)
}

func (r *Runner) globFeatures(patterns []string, crossLanguage bool) ([]*RunFeature, error) {
	goVersion := r.config.Version
	if r.config.Lang == "go" && !strings.HasPrefix(goVersion, "v") && semver.IsValid("v"+goVersion) {
		goVersion = "v" + goVersion
	}

	// Collect all feature dirs that have a lang entry
	var features []*RunFeature
	featuresDir := filepath.Join(r.rootDir, "features")
	err := filepath.WalkDir(featuresDir, func(path string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		// Only files that are feature + ext matter
		name := "feature." + r.config.Lang
		if crossLanguage {
			name = "config.json"
		}
		if filepath.Base(path) != name {
			return nil
		}

		// Get relative, /-slashed, dir
		dir, err := filepath.Rel(featuresDir, filepath.Dir(path))
		if err != nil {
			// Should never happen
			return err
		}
		dir = filepath.ToSlash(dir)
		feature := &RunFeature{Dir: dir}
		if err := feature.Config.LoadFromDir(filepath.Dir(path)); err != nil {
			return fmt.Errorf("failed reading config from %v: %w", path, err)
		}
		if feature.Config.CrossLanguage != crossLanguage {
			return nil
		}

		// If no patterns present, all match. Otherwise, check dir or file on each.
		if len(patterns) > 0 {
			foundMatch := false
			for _, pattern := range patterns {
				pattern = strings.TrimPrefix(pattern, "features/")
				match, err := filepath.Match(pattern, dir)
				if !match && err == nil {
					match, err = filepath.Match(pattern, dir+"/"+name)
				}
				if err != nil {
					return fmt.Errorf("invalid pattern %q: %w", pattern, err)
				} else if match {
					foundMatch = true
					break
				}
			}
			if !foundMatch {
				return nil
			}
		}

		// If there's a min version, check we're within it
		if r.config.Lang == "go" && goVersion != "" && feature.Config.Go.MinVersion != "" {
			if semver.Compare(goVersion, feature.Config.Go.MinVersion) < 0 {
				r.log.Debug("Skipping feature because version too low", "Feature", feature.Dir,
					"MinVersion", feature.Config.Go.MinVersion)
				r.recordSkip(feature.Dir, fmt.Sprintf("requires Go SDK %s or newer", feature.Config.Go.MinVersion))
				return nil
			}
		}
		features = append(features, feature)

		return nil
	})
	return features, err
}
