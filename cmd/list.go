package cmd

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/temporalio/features/harness/go/cmd"
	"github.com/urfave/cli/v2"
)

type inventoryEntry struct {
	Feature             string              `json:"feature"`
	Language            string              `json:"language"`
	Variant             string              `json:"variant"`
	CrossLanguage       bool                `json:"crossLanguage"`
	Implemented         bool                `json:"implemented"`
	Applicability       string              `json:"applicability"`
	ApplicabilityReason string              `json:"applicabilityReason,omitempty"`
	Contract            string              `json:"contract,omitempty"`
	Requirements        featureRequirements `json:"requirements"`
}

type featureRequirements struct {
	RequiredDynamicConfig       map[string]any  `json:"requiredDynamicConfig,omitempty"`
	MinimumSDKVersion           string          `json:"minimumSDKVersion,omitempty"`
	EmbeddedServer              bool            `json:"embeddedServer,omitempty"`
	NexusEndpoint               bool            `json:"nexusEndpoint,omitempty"`
	NoWorkflow                  bool            `json:"noWorkflow,omitempty"`
	UnauthedProxyConnections    int             `json:"unauthedProxyConnections,omitempty"`
	AuthedProxyConnections      int             `json:"authedProxyConnections,omitempty"`
	DynamicConfig               map[string]any  `json:"dynamicConfig,omitempty"`
	ExpectNamespaceCapabilities map[string]bool `json:"expectNamespaceCapabilities,omitempty"`
}

func listCmd() *cli.Command {
	return &cli.Command{
		Name:  "list",
		Usage: "List feature coverage without preparing SDKs",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "json", Usage: "Write the inventory as JSON"},
			&cli.StringFlag{Name: "lang", Usage: "Show only this SDK language"},
		},
		Action: func(ctx *cli.Context) error {
			lang := ctx.String("lang")
			if lang != "" {
				var err error
				lang, err = normalizeLangName(lang)
				if err != nil {
					return err
				}
			}
			features, err := discoverFeatures(rootDir())
			if err != nil {
				return err
			}
			rows, err := listFeatures(features, ctx.Args().Slice(), lang)
			if err != nil {
				return err
			}
			if ctx.Bool("json") {
				return json.NewEncoder(ctx.App.Writer).Encode(rows)
			}
			for _, row := range rows {
				if _, err := fmt.Fprintf(ctx.App.Writer, "%s\t%s\t%s\t%t\t%s\n",
					row.Feature, row.Language, row.Variant, row.Implemented, row.Applicability); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func listFeatures(features []*discoveredFeature, patterns []string, lang string) ([]inventoryEntry, error) {
	rows := []inventoryEntry{}
	for _, feature := range features {
		files := []string{"config.json"}
		if !feature.Config.CrossLanguage {
			files = nil
			for _, language := range feature.languages {
				files = append(files, "feature."+language)
			}
		}
		match, err := matchesFeature(patterns, feature.Dir, files...)
		if err != nil {
			return nil, err
		}
		if !match {
			continue
		}
		for _, language := range featureLanguages {
			if lang != "" && lang != language {
				continue
			}
			implemented := slices.Contains(feature.languages, language)
			applicability := "unknown"
			if implemented {
				applicability = "applicable"
			}
			declaration := feature.Config.Applicability[language]
			if declaration.Status != "" {
				applicability = declaration.Status
			}
			for _, variant := range featureVariants(feature.Config) {
				rows = append(rows, inventoryEntry{
					Feature: feature.Dir, Language: language, Variant: variant.Name,
					CrossLanguage: feature.Config.CrossLanguage, Implemented: implemented,
					Applicability: applicability, ApplicabilityReason: declaration.Reason,
					Contract: feature.Config.Contract, Requirements: requirementsFor(feature, language, variant),
				})
			}
		}
	}
	return rows, nil
}

func featureVariants(config cmd.RunFeatureConfig) []cmd.RunVariantConfig {
	if len(config.RunVariants) == 0 {
		return []cmd.RunVariantConfig{{}}
	}
	return config.RunVariants
}

func requirementsFor(feature *discoveredFeature, language string, variant cmd.RunVariantConfig) featureRequirements {
	config := feature.Config
	requirements := featureRequirements{
		RequiredDynamicConfig:       config.RequiredDynamicConfig,
		EmbeddedServer:              variant.Name != "",
		NexusEndpoint:               config.NeedsNexusEndpoint || strings.HasPrefix(feature.Dir, nexusFeatureDirPrefix),
		NoWorkflow:                  config.NoWorkflow,
		UnauthedProxyConnections:    config.ExpectUnauthedProxyCount,
		AuthedProxyConnections:      config.ExpectAuthedProxyCount,
		DynamicConfig:               variant.DynamicConfig,
		ExpectNamespaceCapabilities: variant.ExpectNamespaceCapabilities,
	}
	if language == "go" {
		requirements.MinimumSDKVersion = config.Go.MinVersion
	}
	return requirements
}
