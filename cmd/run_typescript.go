package cmd

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/temporalio/features/harness/go/cmd"
	"github.com/temporalio/features/sdkbuild"
)

// BuildTypeScriptProgram prepares a TypeScript run without running it. The
// preparer config directory if present is expected to be a subdirectory name
// just beneath the root directory.
func (p *Preparer) BuildTypeScriptProgram(ctx context.Context) (sdkbuild.Program, error) {
	p.log.Info("Building TypeScript project", "DirName", p.config.DirName)

	version, err := p.typeScriptVersion()
	if err != nil {
		return nil, fmt.Errorf("failed selecting TypeScript SDK version: %w", err)
	}
	p.log.Info("Selected TypeScript SDK", "Version", version)

	var dependencies map[string]string
	var excludes []string
	if p.config.crossLanguage {
		tracingVersion := strings.TrimPrefix(version, "v")
		if strings.ContainsAny(version, `/\`) {
			path, err := filepath.Abs(filepath.Join(version, "contrib", "interceptors-opentelemetry"))
			if err != nil {
				return nil, err
			}
			tracingVersion = "link:" + path
		}
		dependencies = map[string]string{
			"@temporalio/interceptors-opentelemetry": tracingVersion,
			"@opentelemetry/api":                     "1.9.0",
			"@opentelemetry/resources":               "^1.30.1",
			"@opentelemetry/resources-v2":            "npm:@opentelemetry/resources@^2.12.2",
			"@opentelemetry/sdk-trace-base":          "^1.30.1",
			"@opentelemetry/sdk-trace-node":          "^2.12.2",
		}
	} else {
		// Cross-language participants may depend on newer SDK APIs than the ordinary
		// features selected for a historical single-language run.
		runner := NewRunner(RunConfig{})
		runner.rootDir = p.rootDir
		features, err := runner.GlobCrossLanguageFeatures(nil)
		if err != nil {
			return nil, err
		}
		for _, feature := range features {
			excludes = append(excludes, "features/"+feature.Dir)
		}
	}
	prog, err := sdkbuild.BuildTypeScriptProgram(ctx, sdkbuild.BuildTypeScriptProgramOptions{
		BaseDir:            p.rootDir,
		DirName:            p.config.DirName,
		Version:            version,
		MoreDependencies:   dependencies,
		AdditionalExcludes: excludes,
		TSConfigPaths: map[string][]string{
			"@temporalio/harness": {"./tslib/harness/ts/harness.js", "./harness/ts/harness.ts"},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("failed preparing: %w", err)
	}
	return prog, nil
}

func (p *Preparer) typeScriptVersion() (string, error) {
	if p.config.Version != "" {
		return p.config.Version, nil
	}
	// Resolve once so every SDK package uses the same exact release, independent
	// of the reproducible repository build's package.json pins.
	return fetchLatestSdkVersion("typescript")
}

// RunTypeScriptExternal runs the TS harness in an external process. This expects the
// server to already be started.
func (r *Runner) RunTypeScriptExternal(ctx context.Context, run *cmd.Run) error {
	// If program not built, build it
	if r.program == nil {
		var err error
		if r.program, err = NewPreparer(r.config.PrepareConfig).BuildTypeScriptProgram(ctx); err != nil {
			return err
		}
	}
	if r.resolvedTSVersion == "" && r.config.Version == "" {
		r.resolvedTSVersion = installedTypeScriptVersion(r.program.Dir())
	}

	// Build args
	args := []string{
		"./tslib/harness/ts/main.js",
		"--server",
		r.config.Server,
		"--namespace",
		r.config.Namespace,
	}
	if r.config.ClientCertPath != "" {
		clientCertPath, err := filepath.Abs(r.config.ClientCertPath)
		if err != nil {
			return err
		}
		args = append(args, "--client-cert-path", clientCertPath)
	}
	if r.config.ClientKeyPath != "" {
		clientKeyPath, err := filepath.Abs(r.config.ClientKeyPath)
		if err != nil {
			return err
		}
		args = append(args, "--client-key-path", clientKeyPath)
	}
	if r.config.CACertPath != "" {
		caCertPath, err := filepath.Abs(r.config.CACertPath)
		if err != nil {
			return err
		}
		args = append(args, "--ca-cert-path", caCertPath)
	}
	if r.config.HTTPProxyURL != "" {
		args = append(args, "--http-proxy-url", r.config.HTTPProxyURL)
	}
	if r.config.TLSServerName != "" {
		args = append(args, "--tls-server-name", r.config.TLSServerName)
	}
	if r.config.SummaryURI != "" {
		args = append(args, "--summary-uri", r.config.SummaryURI)
	}
	args = append(args, run.ToArgs()...)

	// Run
	cmd, err := r.program.NewCommand(ctx, args...)
	if err == nil {
		applyNamespaceCapabilitiesEnv(cmd, r.config.NamespaceCapabilitiesJSON)
		r.log.Debug("Running TypeScript separately", "Args", cmd.Args)
		err = cmd.Run()
	}
	if err != nil {
		return fmt.Errorf("failed running: %w", err)
	}
	return nil
}
