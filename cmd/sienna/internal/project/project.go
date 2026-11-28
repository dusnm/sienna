// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

// Package project locates and describes sienna projects.
package project

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
)

// ManifestFile marks the root of a sienna project.
const ManifestFile = ".sienna.json"

// SiennaModule is the framework's module path.
const SiennaModule = "github.com/dusnm/sienna"

// Kinds of projects.
const (
	KindWeb  = "web"
	KindAPI  = "api"
	KindFull = "full"
)

// ErrNotFound is returned when no sienna project encloses a directory.
var ErrNotFound = errors.New("not inside a sienna project (no " + ManifestFile + " found); run `sienna init` first")

// Manifest is the content of .sienna.json.
type Manifest struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Module string `json:"module"`
}

// HasWeb reports whether the project has HTML pages.
func (m Manifest) HasWeb() bool { return m.Kind == KindWeb || m.Kind == KindFull }

// HasAPI reports whether the project has a JSON API.
func (m Manifest) HasAPI() bool { return m.Kind == KindAPI || m.Kind == KindFull }

// Project is a located sienna project.
type Project struct {
	Root string
	Manifest
}

// Find walks up from dir to the nearest directory containing .sienna.json.
func Find(dir string) (*Project, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}

	for {
		data, err := os.ReadFile(filepath.Join(dir, ManifestFile))
		if err == nil {
			var m Manifest
			if err := json.Unmarshal(data, &m); err != nil {
				return nil, fmt.Errorf("reading %s: %w", filepath.Join(dir, ManifestFile), err)
			}

			return &Project{Root: dir, Manifest: m}, nil
		}

		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, ErrNotFound
		}

		dir = parent
	}
}

// WriteManifest writes .sienna.json into root.
func WriteManifest(root string, m Manifest) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(filepath.Join(root, ManifestFile), append(data, '\n'), 0o644)
}

var (
	modulePathRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~-]*(/[A-Za-z0-9._~-]+)*$`)
	nameRe       = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	identRe      = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	pkgRe        = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
)

// ValidModulePath does a conservative syntax check of a module path.
func ValidModulePath(p string) error {
	if !modulePathRe.MatchString(p) || strings.Contains(p, "..") {
		return fmt.Errorf("invalid module path %q", p)
	}

	return nil
}

// ValidName checks an application name, which is used for the binary,
// socket, systemd unit and NGINX upstream.
func ValidName(n string) error {
	if !nameRe.MatchString(n) {
		return fmt.Errorf("invalid app name %q: use lowercase letters, digits and dashes, starting with a letter", n)
	}

	return nil
}

// NameFromModule derives an application name from a module path.
func NameFromModule(module string) string {
	name := module[strings.LastIndex(module, "/")+1:]
	name = strings.ToLower(name)
	name = strings.TrimSuffix(name, ".git")

	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == '.':
			b.WriteByte('-')
		}
	}

	return strings.Trim(b.String(), "-")
}

// ValidPackage checks a Go package directory name.
func ValidPackage(s string) error {
	if !pkgRe.MatchString(s) {
		return fmt.Errorf("invalid package name %q: use lowercase letters and digits, starting with a letter", s)
	}

	return nil
}

// ValidIdent checks a lowercase snake_case identifier.
func ValidIdent(s string) error {
	if !identRe.MatchString(s) {
		return fmt.Errorf("invalid name %q: use lowercase letters, digits and underscores, starting with a letter", s)
	}

	return nil
}

var initialisms = map[string]bool{
	"api": true, "id": true, "ip": true, "url": true, "uri": true, "http": true,
	"json": true, "html": true, "sql": true, "jwt": true, "oauth": true, "csv": true,
}

// Camel converts snake_case to CamelCase ("list_all" → "ListAll", "api_key" → "APIKey").
func Camel(s string) string {
	var b strings.Builder
	for part := range strings.SplitSeq(s, "_") {
		if part == "" {
			continue
		}

		if initialisms[part] {
			b.WriteString(strings.ToUpper(part))
			continue
		}

		b.WriteString(strings.ToUpper(part[:1]) + part[1:])
	}

	return b.String()
}

// ReadModulePath returns the module path declared in root/go.mod.
func ReadModulePath(root string) (string, error) {
	f, err := os.Open(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if mod, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "module "); ok {
			return strings.Trim(strings.TrimSpace(mod), `"`), nil
		}
	}

	if err := sc.Err(); err != nil {
		return "", err
	}

	return "", errors.New("go.mod has no module directive")
}

// Version returns the CLI version: override when set, else the version
// recorded in the binary's build info ("(devel)" for local builds).
func Version(override string) string {
	if override != "" {
		return override
	}

	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version
	}

	return "(devel)"
}

// IsRelease reports whether v is a version a go.mod can require.
func IsRelease(v string) bool {
	return strings.HasPrefix(v, "v") && v != "(devel)" && !strings.HasSuffix(v, "+dirty")
}

// LoadDotEnv parses a .env file: KEY=VALUE lines, optional "export ",
// '#' comments, and single or double quoted values. A missing file yields
// no values and no error.
func LoadDotEnv(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}

	if err != nil {
		return nil, err
	}

	return ParseDotEnv(string(data))
}

// ParseDotEnv parses .env file contents.
func ParseDotEnv(s string) (map[string]string, error) {
	env := map[string]string{}
	for i, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		line = strings.TrimPrefix(line, "export ")
		key, val, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return nil, fmt.Errorf(".env line %d: expected KEY=VALUE", i+1)
		}

		val = strings.TrimSpace(val)
		switch {
		case len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"':
			val = strings.NewReplacer(`\n`, "\n", `\"`, `"`, `\\`, `\`).Replace(val[1 : len(val)-1])
		case len(val) >= 2 && val[0] == '\'' && val[len(val)-1] == '\'':
			val = val[1 : len(val)-1]
		default:
			if j := strings.Index(val, " #"); j >= 0 {
				val = strings.TrimSpace(val[:j])
			}
		}

		env[key] = val
	}

	return env, nil
}

// Environ merges extra into the current process environment.
func Environ(extra map[string]string) []string {
	env := os.Environ()
	for k, v := range extra {
		env = append(env, k+"="+v)
	}

	return env
}
