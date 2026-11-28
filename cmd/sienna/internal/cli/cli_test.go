// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dusnm/sienna/cmd/sienna/internal/cli"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}

	return root
}

func run(t *testing.T, dir string, args ...string) (string, string, int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := cli.Run(args, cli.IO{Stdout: &out, Stderr: &errOut, Dir: dir, Version: "(devel)"})

	return out.String(), errOut.String(), code
}

func goCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// testArgs runs generated tests with the race detector when cgo is
// available, since it requires it.
func testArgs(t *testing.T) []string {
	t.Helper()
	out, err := exec.Command("go", "env", "CGO_ENABLED").Output()
	if err == nil && strings.TrimSpace(string(out)) == "1" {
		return []string{"test", "-race", "./..."}
	}

	return []string{"test", "./..."}
}

func TestInitRequiresVersionOrReplace(t *testing.T) {
	_, stderr, code := run(t, t.TempDir(), "init", "example.com/demo", "--no-git", "--no-tidy")
	if code != 1 || !strings.Contains(stderr, "--replace") {
		t.Fatalf("code %d: %s", code, stderr)
	}
}

func TestInitEveryKindCompilesAndPasses(t *testing.T) {
	if testing.Short() {
		t.Skip("builds generated projects")
	}

	for _, kind := range []string{"web", "api", "full"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			_, stderr, code := run(t, dir, "init", "--kind", kind, "--no-git", "--replace", repoRoot(t), "example.com/demo")
			if code != 0 {
				t.Fatalf("init: %s", stderr)
			}

			p := filepath.Join(dir, "demo")
			goCmd(t, p, "vet", "./...")
			goCmd(t, p, testArgs(t)...)

			if _, err := os.Stat(filepath.Join(p, "templates")); (err == nil) != (kind != "api") {
				t.Errorf("templates dir presence wrong for %s", kind)
			}

			env, err := os.ReadFile(filepath.Join(p, ".env"))
			if err != nil || !strings.Contains(string(env), "APP_DEV=1") {
				t.Errorf(".env: %v", err)
			}

			if st, _ := os.Stat(filepath.Join(p, ".env")); st.Mode().Perm() != 0o600 {
				t.Errorf(".env mode %v", st.Mode().Perm())
			}
		})
	}
}

func TestNewAndRoutes(t *testing.T) {
	if testing.Short() {
		t.Skip("builds generated projects")
	}

	dir := t.TempDir()
	if _, stderr, code := run(t, dir, "init", "--no-git", "--replace", repoRoot(t), "example.com/shop", "shop"); code != 0 {
		t.Fatalf("init: %s", stderr)
	}

	p := filepath.Join(dir, "shop")
	sub := filepath.Join(p, "pkg") // commands work from subdirectories too
	for _, args := range [][]string{
		{"new", "handler", "orders/list", "--api"},
		{"new", "handler", "orders/create", "--api", "--method", "POST", "--path", "/orders"},
		{"new", "handler", "orders/remove", "--api", "--method", "DELETE", "--path", "/orders/{id}"},
		{"new", "handler", "reports/daily"},
		{"new", "page", "about"},
		{"new", "middleware", "timing"},
		{"new", "authenticator", "api_key"},
	} {
		if _, stderr, code := run(t, sub, args...); code != 0 {
			t.Fatalf("%v: %s", args, stderr)
		}
	}

	if _, stderr, code := run(t, p, "new", "page", "about"); code != 1 || !strings.Contains(stderr, "already exists") {
		t.Fatalf("overwrite not refused: %d %s", code, stderr)
	}

	goCmd(t, p, "vet", "./...")
	goCmd(t, p, testArgs(t)...)

	stdout, stderr, code := run(t, p, "routes", "--json")
	if code != 0 {
		t.Fatalf("routes: %s", stderr)
	}

	var table cli.RouteTable
	if err := json.Unmarshal([]byte(stdout), &table); err != nil {
		t.Fatal(err)
	}

	patterns := map[string]bool{}
	for _, r := range table.Routes {
		patterns[r.Pattern] = true
	}

	for _, want := range []string{
		"GET /api/v1/orders/list", "POST /api/v1/orders", "DELETE /api/v1/orders/{id}",
		"GET /reports/daily", "GET /about", "GET /{$}",
	} {
		if !patterns[want] {
			t.Errorf("route %q missing from %v", want, patterns)
		}
	}

	if len(table.Middleware) == 0 || table.Middleware[0] != "middleware.Recover" {
		t.Errorf("global middleware %v", table.Middleware)
	}
}

func TestHelpAndUnknown(t *testing.T) {
	if out, _, code := run(t, "", "help"); code != 0 || !strings.Contains(out, "init [flags]") {
		t.Fatalf("help: %d %s", code, out)
	}

	if _, _, code := run(t, "", "nope"); code != 2 {
		t.Fatalf("unknown command exit %d", code)
	}

	if _, stderr, code := run(t, "", "new", "-h"); code != 0 || !strings.Contains(stderr, "authenticator") {
		t.Fatalf("new -h: %d %s", code, stderr)
	}

	if _, stderr, code := run(t, t.TempDir(), "routes"); code != 1 || !strings.Contains(stderr, "sienna init") {
		t.Fatalf("routes outside project: %d %s", code, stderr)
	}
}
