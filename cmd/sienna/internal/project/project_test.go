// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package project

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseDotEnv(t *testing.T) {
	env, err := ParseDotEnv(`
# comment
APP_DEV=1
export APP_ADDR = localhost:9000
APP_KEY=abc+/def==   # trailing comment
QUOTED="a \"b\" c"
SINGLE='x # not a comment'
EMPTY=
`)
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"APP_DEV":  "1",
		"APP_ADDR": "localhost:9000",
		"APP_KEY":  "abc+/def==",
		"QUOTED":   `a "b" c`,
		"SINGLE":   "x # not a comment",
		"EMPTY":    "",
	}

	for k, v := range want {
		if env[k] != v {
			t.Errorf("%s = %q, want %q", k, env[k], v)
		}
	}

	if _, err := ParseDotEnv("NOEQUALS"); err == nil {
		t.Error("expected error for a line without =")
	}
}

func TestNames(t *testing.T) {
	cases := map[string]string{
		"example.com/demo":        "demo",
		"github.com/me/My_App.go": "my-app-go",
		"codeberg.org/x/web-ring": "web-ring",
	}

	for in, want := range cases {
		if got := NameFromModule(in); got != want {
			t.Errorf("NameFromModule(%q) = %q, want %q", in, got, want)
		}
	}

	for in, want := range map[string]string{"list": "List", "list_all": "ListAll", "api_key": "APIKey", "user_id": "UserID"} {
		if got := Camel(in); got != want {
			t.Errorf("Camel(%q) = %q, want %q", in, got, want)
		}
	}

	if ValidModulePath("example.com/ok") != nil || ValidModulePath("bad path") == nil || ValidModulePath("a/../b") == nil {
		t.Error("ValidModulePath")
	}
}

func TestFind(t *testing.T) {
	root := t.TempDir()
	if err := WriteManifest(root, Manifest{Name: "x", Kind: KindAPI, Module: "example.com/x"}); err != nil {
		t.Fatal(err)
	}

	deep := filepath.Join(root, "pkg", "a", "b")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}

	p, err := Find(deep)
	if err != nil || p.Root != root || !p.HasAPI() || p.HasWeb() {
		t.Fatalf("Find = %+v, %v", p, err)
	}

	if _, err := Find(t.TempDir()); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}
