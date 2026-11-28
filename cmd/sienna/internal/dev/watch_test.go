// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package dev

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestScanAndChanged(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("main.go", "package main")
	write("go.mod", "module x")
	write(".env", "A=1")
	write("templates/index.html", "x")
	write(".sienna/dev/x.go", "ignored")
	write("pkg/a/a.go", "package a")
	write("README.md", "ignored")

	a, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}

	keys := make([]string, 0, len(a))
	for k := range a {
		keys = append(keys, k)
	}

	slices.Sort(keys)
	if want := []string{".env", "go.mod", "main.go", "pkg/a/a.go"}; !slices.Equal(keys, want) {
		t.Fatalf("watched %v, want %v", keys, want)
	}

	write("pkg/a/a.go", "package a // changed")
	future := time.Now().Add(time.Hour)
	_ = os.Chtimes(filepath.Join(root, "pkg/a/a.go"), future, future)
	write("pkg/b/b.go", "package b")
	_ = os.Remove(filepath.Join(root, "main.go"))
	write("templates/index.html", "changed")

	b, _ := Scan(root)
	changed := Changed(a, b)
	slices.Sort(changed)
	if want := []string{"main.go", "pkg/a/a.go", "pkg/b/b.go"}; !slices.Equal(changed, want) {
		t.Fatalf("changed %v, want %v", changed, want)
	}
}
