// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

// Package dev implements `sienna dev`: build, run, and rebuild/restart on
// source changes.
package dev

import (
	"io/fs"
	"path/filepath"
	"strings"
	"time"
)

// skipDirs are never watched.
var skipDirs = map[string]bool{
	".git": true, ".sienna": true, "dist": true, "node_modules": true, "vendor": true,
	// Served from disk in development, so changes need no rebuild.
	"templates": true, "assets": true,
}

type stamp struct {
	mod  time.Time
	size int64
}

// Snapshot maps watched files to their modification stamps.
type Snapshot map[string]stamp

// watched reports whether a file affects the build or the runtime env.
func watched(rel string) bool {
	base := filepath.Base(rel)
	switch {
	case strings.HasSuffix(base, ".go"):
		return true
	case base == "go.mod" || base == "go.sum" || base == ".env":
		return filepath.Dir(rel) == "."
	}

	return false
}

// Scan walks root and stamps every watched file.
func Scan(root string) (Snapshot, error) {
	snap := Snapshot{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			// Files can vanish mid-walk (editor swap files); ignore.
			return nil
		}

		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			if rel != "." && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}

			return nil
		}

		if !watched(rel) {
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return nil
		}

		snap[rel] = stamp{mod: info.ModTime(), size: info.Size()}

		return nil
	})

	return snap, err
}

// Changed returns the files added, removed or modified between a and b.
func Changed(a, b Snapshot) []string {
	var out []string
	for k, v := range b {
		if old, ok := a[k]; !ok || old != v {
			out = append(out, k)
		}
	}

	for k := range a {
		if _, ok := b[k]; !ok {
			out = append(out, k)
		}
	}

	return out
}
