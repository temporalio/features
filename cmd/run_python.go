package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/temporalio/features/harness/go/cmd"
	"github.com/temporalio/features/sdkbuild"
)

// PreparePythonExternal prepares a Python run without running it. The preparer
// config directory if present is expected to be a subdirectory name just
// beneath the root directory.
func (p *Preparer) BuildPythonProgram(ctx context.Context) (sdkbuild.Program, error) {
	p.log.Info("Building Python project", "DirName", p.config.DirName)

	// Get version from pyproject.toml if not present.
	// If no version constraint is specified, version stays empty
	// and the package manager will resolve to the latest release.
	version := p.config.Version
	versionFromPyProj := ""
	if version == "" {
		b, err := os.ReadFile(filepath.Join(p.rootDir, "pyproject.toml"))
		if err != nil {
			return nil, fmt.Errorf("failed reading pyproject.toml: %w", err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if strings.Contains(line, "temporalio") {
				extracted := line[strings.Index(line, `"`)+1 : strings.LastIndex(line, `"`)]
				// Only treat as a version constraint if it contains specifiers.
				// A bare package name like "temporalio" means no constraint.
				if extracted != "temporalio" {
					version = extracted
					versionFromPyProj = version
				}
				break
			}
		}
	}

	prog, err := sdkbuild.BuildPythonProgram(ctx, sdkbuild.BuildPythonProgramOptions{
		BaseDir:           p.rootDir,
		DirName:           p.config.DirName,
		Version:           version,
		VersionFromPyProj: versionFromPyProj,
	})
	if err != nil {
		return nil, fmt.Errorf("failed preparing: %w", err)
	}
	return prog, nil
}

// RunPythonExternal runs the Python run in an external process. This expects
// the server to already be started.
func (r *Runner) RunPythonExternal(ctx context.Context, run *cmd.Run) error {
	// If program not built, build it
	if r.program == nil {
		var err error
		if r.program, err = NewPreparer(r.config.PrepareConfig).BuildPythonProgram(ctx); err != nil {
			return err
		}
	}

	// Build args
	args := []string{"harness.python.main", "--server", r.config.Server, "--namespace", r.config.Namespace}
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
		r.log.Debug("Running Python separately", "Args", cmd.Args)
		err = cmd.Run()
	}
	if err != nil {
		return fmt.Errorf("failed running: %w", err)
	}
	return nil
}
