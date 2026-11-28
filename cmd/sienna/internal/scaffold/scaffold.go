// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

// Package scaffold generates new sienna projects.
//
// Templates live in templates/init and use text/template with [[ ]]
// delimiters, so generated html/template files can use {{ }} freely. File
// name suffixes select files by project kind: name.web.tmpl (web and
// full), name.api.tmpl (api and full) and name.tmpl (always).
package scaffold

import (
	"bytes"
	"crypto/rand"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/dusnm/sienna/cmd/sienna/internal/project"
)

//go:embed all:templates
var templatesFS embed.FS

// placeholderVersion is required together with a replace directive when
// no released sienna version is known.
const placeholderVersion = "v0.0.0-00010101000000-000000000000"

// Options configures Init.
type Options struct {
	Module  string
	Dir     string
	Name    string
	Kind    string
	Version string // sienna version to require
	Replace string // local sienna checkout for a replace directive
	Tidy    bool
	Git     bool
	Force   bool
	Log     func(format string, args ...any)
}

type data struct {
	Module     string
	Name       string
	Kind       string
	Web        bool
	API        bool
	SessionKey string
	APIToken   string
}

// renames maps template file names to output names.
var renames = map[string]string{
	"gitignore":   ".gitignore",
	"env.example": ".env.example",
}

// Init creates a project.
func Init(o Options) error {
	if o.Log == nil {
		o.Log = func(string, ...any) {}
	}

	if err := project.ValidModulePath(o.Module); err != nil {
		return err
	}

	if err := project.ValidName(o.Name); err != nil {
		return fmt.Errorf("%w (set one with --name)", err)
	}

	switch o.Kind {
	case project.KindWeb, project.KindAPI, project.KindFull:
	default:
		return fmt.Errorf("unknown kind %q: use web, api or full", o.Kind)
	}

	if o.Replace != "" {
		abs, err := filepath.Abs(o.Replace)
		if err != nil {
			return err
		}

		if mod, err := project.ReadModulePath(abs); err != nil || mod != project.SiennaModule {
			return fmt.Errorf("--replace %s is not a checkout of %s", o.Replace, project.SiennaModule)
		}

		o.Replace = abs
		if !project.IsRelease(o.Version) {
			o.Version = placeholderVersion
		}
	} else if !project.IsRelease(o.Version) {
		return fmt.Errorf(
			"this sienna binary has no release version (%s); pass --version vX.Y.Z or --replace /path/to/sienna",
			o.Version,
		)
	}

	if err := prepareDir(o.Dir, o.Force); err != nil {
		return err
	}

	m := project.Manifest{Name: o.Name, Kind: o.Kind, Module: o.Module}
	d := data{
		Module:     o.Module,
		Name:       o.Name,
		Kind:       o.Kind,
		Web:        m.HasWeb(),
		API:        m.HasAPI(),
		SessionKey: randomBase64(32),
		APIToken:   randomBase64(32),
	}

	files, err := renderAll(d)
	if err != nil {
		return err
	}

	// .env is .env.example with fresh secrets; the example keeps them empty.
	example := d
	example.SessionKey, example.APIToken = "", ""
	exampleFiles, err := renderAll(example)
	if err != nil {
		return err
	}

	files[".env"] = files[".env.example"]
	files[".env.example"] = exampleFiles[".env.example"]
	files["go.mod"] = []byte(goMod(o))

	for name, content := range files {
		dst := filepath.Join(o.Dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}

		mode := fs.FileMode(0o644)
		if name == ".env" {
			mode = 0o600
		}

		if err := os.WriteFile(dst, content, mode); err != nil {
			return err
		}
	}

	if err := project.WriteManifest(o.Dir, m); err != nil {
		return err
	}

	o.Log("created %s (%s, %d files)", o.Dir, o.Kind, len(files)+1)

	if o.Tidy {
		if _, err := exec.LookPath("go"); err != nil {
			o.Log("go not found in PATH; run `go mod tidy` yourself")
		} else if err := run(o.Dir, "go", "mod", "tidy"); err != nil {
			return fmt.Errorf("go mod tidy: %w", err)
		}
	}

	if o.Git {
		if _, err := exec.LookPath("git"); err != nil {
			o.Log("git not found in PATH; skipping git init")
		} else if _, err := os.Stat(filepath.Join(o.Dir, ".git")); errors.Is(err, os.ErrNotExist) {
			if err := run(o.Dir, "git", "init", "--quiet"); err != nil {
				return fmt.Errorf("git init: %w", err)
			}
		}
	}

	return nil
}

// renderAll renders every template applicable to d.Kind and returns the
// files keyed by slash-separated output path. Go sources are gofmt'ed.
func renderAll(d data) (map[string][]byte, error) {
	out := map[string][]byte{}
	root := "templates/init"

	err := fs.WalkDir(templatesFS, root, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}

		rel := strings.TrimPrefix(p, root+"/")
		name, ok := strings.CutSuffix(rel, ".tmpl")
		if !ok {
			return fmt.Errorf("scaffold: %s lacks the .tmpl suffix", p)
		}

		switch {
		case strings.HasSuffix(name, ".web"):
			if !d.Web {
				return nil
			}

			name = strings.TrimSuffix(name, ".web")
		case strings.HasSuffix(name, ".api"):
			if !d.API {
				return nil
			}

			name = strings.TrimSuffix(name, ".api")
		}

		if r, ok := renames[path.Base(name)]; ok {
			name = path.Join(path.Dir(name), r)
			name = strings.TrimPrefix(name, "./")
		}

		src, err := templatesFS.ReadFile(p)
		if err != nil {
			return err
		}

		content, err := execute(rel, string(src), d)
		if err != nil {
			return err
		}

		if strings.HasSuffix(name, ".go") {
			if content, err = format.Source(content); err != nil {
				return fmt.Errorf("scaffold: formatting %s: %w", name, err)
			}
		}

		out[name] = content

		return nil
	})

	return out, err
}

func execute(name, src string, d any) ([]byte, error) {
	t, err := template.New(name).Delims("[[", "]]").Option("missingkey=error").Parse(src)
	if err != nil {
		return nil, fmt.Errorf("scaffold: parsing %s: %w", name, err)
	}

	var buf bytes.Buffer
	if err := t.Execute(&buf, d); err != nil {
		return nil, fmt.Errorf("scaffold: executing %s: %w", name, err)
	}

	return buf.Bytes(), nil
}

func goMod(o Options) string {
	var b strings.Builder
	fmt.Fprintf(&b, "module %s\n\ngo 1.26\n\nrequire %s %s\n", o.Module, project.SiennaModule, o.Version)
	if o.Replace != "" {
		fmt.Fprintf(&b, "\nreplace %s => %s\n", project.SiennaModule, o.Replace)
	}

	return b.String()
}

func prepareDir(dir string, force bool) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return os.MkdirAll(dir, 0o755)
	}

	if err != nil {
		return err
	}

	for _, e := range entries {
		if e.Name() == ".git" {
			continue
		}

		if !force {
			return fmt.Errorf("%s is not empty (use --force to scaffold into it anyway)", dir)
		}
	}

	return nil
}

func randomBase64(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)

	return base64.StdEncoding.EncodeToString(b)
}

func run(dir string, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")

	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w\n%s", err, out)
	}

	return nil
}
