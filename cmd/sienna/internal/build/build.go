// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

// Package build implements `sienna build`: static, versioned binaries and
// optional deployment files (systemd unit, NGINX config).
package build

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"text/template"

	"github.com/dusnm/sienna/cmd/sienna/internal/project"
)

// Options configures Run.
type Options struct {
	Project  *project.Project
	Targets  []string // "os/arch"; empty means the host platform
	Version  string   // empty: git describe, else "dev"
	Output   string   // default "dist"
	Deploy   bool
	WebGroup string // default "www-data"
	Domain   string // default "example.com"
	Stdout   io.Writer
	Stderr   io.Writer
}

var targetRe = regexp.MustCompile(`^[a-z0-9]+/[a-z0-9]+$`)

// Run builds the project.
func Run(o Options) error {
	if o.Output == "" {
		o.Output = "dist"
	}

	if o.WebGroup == "" {
		o.WebGroup = "www-data"
	}

	if o.Domain == "" {
		o.Domain = "example.com"
	}

	out := o.Output
	if !filepath.IsAbs(out) {
		out = filepath.Join(o.Project.Root, out)
	}

	if o.Version == "" {
		o.Version = gitVersion(o.Project.Root)
	}

	targets := o.Targets
	host := len(targets) == 0
	if host {
		targets = []string{runtime.GOOS + "/" + runtime.GOARCH}
	}

	for _, t := range targets {
		if !targetRe.MatchString(t) {
			return fmt.Errorf("invalid target %q: use os/arch, e.g. linux/amd64", t)
		}

		goos, goarch, _ := strings.Cut(t, "/")
		name := o.Project.Name
		if !host {
			name += "-" + goos + "-" + goarch
		}

		if goos == "windows" {
			name += ".exe"
		}

		bin := filepath.Join(out, name)
		cmd := exec.Command("go", "build",
			"-trimpath",
			"-ldflags", "-s -w -X main.version="+o.Version,
			"-o", bin,
			".",
		)
		cmd.Dir = o.Project.Root
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch, "GOWORK=off")
		cmd.Stdout, cmd.Stderr = o.Stdout, o.Stderr

		if err := cmd.Run(); err != nil {
			return fmt.Errorf("building %s: %w", t, err)
		}

		rel, _ := filepath.Rel(o.Project.Root, bin)
		fmt.Fprintf(o.Stdout, "built %s (%s, %s)\n", rel, t, o.Version)
	}

	if !o.Deploy {
		return nil
	}

	files, err := DeployFiles(DeployData{Name: o.Project.Name, WebGroup: o.WebGroup, Domain: o.Domain, Web: o.Project.HasWeb()})
	if err != nil {
		return err
	}

	dir := filepath.Join(out, "deploy")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o644); err != nil {
			return err
		}

		rel, _ := filepath.Rel(o.Project.Root, filepath.Join(dir, name))
		fmt.Fprintf(o.Stdout, "wrote %s\n", rel)
	}

	return nil
}

func gitVersion(root string) string {
	cmd := exec.Command("git", "describe", "--tags", "--always", "--dirty")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return "dev"
	}

	return strings.TrimSpace(string(out))
}

// DeployData parameterizes the deployment templates.
type DeployData struct {
	Name     string
	WebGroup string
	Domain   string
	Web      bool
}

// DeployFiles renders the deployment files, keyed by file name.
func DeployFiles(d DeployData) (map[string][]byte, error) {
	files := map[string]string{
		d.Name + ".service": unitTmpl,
		"nginx.conf":        nginxTmpl,
		"env.example":       envTmpl,
		"README.deploy.md":  readmeTmpl,
	}

	out := map[string][]byte{}
	for name, src := range files {
		t, err := template.New(name).Delims("[[", "]]").Option("missingkey=error").Parse(src)
		if err != nil {
			return nil, err
		}

		var buf bytes.Buffer
		if err := t.Execute(&buf, d); err != nil {
			return nil, err
		}

		out[name] = buf.Bytes()
	}

	return out, nil
}
