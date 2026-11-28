// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package generate

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
)

// InsertRoute adds line just above the marker comment and importPath to
// the file's imports. It reports false (and leaves src alone) when the
// marker is missing. The result is gofmt'ed, which also sorts imports.
func InsertRoute(src []byte, marker, line, importPath string) ([]byte, bool, error) {
	if !hasMarker(src, marker) {
		return src, false, nil
	}

	src, err := addImport(src, importPath)
	if err != nil {
		return nil, false, err
	}

	var out bytes.Buffer
	inserted := false
	for l := range strings.SplitAfterSeq(string(src), "\n") {
		trimmed := strings.TrimSpace(l)
		if !inserted && trimmed == marker {
			indent := l[:len(l)-len(strings.TrimLeft(l, " \t"))]
			out.WriteString(indent + line + "\n")
			inserted = true
		}

		out.WriteString(l)
	}

	formatted, err := format.Source(out.Bytes())
	if err != nil {
		return nil, false, fmt.Errorf("routes file does not compile after insertion: %w", err)
	}

	return formatted, true, nil
}

func hasMarker(src []byte, marker string) bool {
	for l := range strings.SplitSeq(string(src), "\n") {
		if strings.TrimSpace(l) == marker {
			return true
		}
	}

	return false
}

// addImport inserts importPath into the last parenthesized import block
// unless it is already imported.
func addImport(src []byte, importPath string) ([]byte, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "routes.go", src, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}

	for _, imp := range f.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); p == importPath {
			return src, nil
		}
	}

	var last *ast.GenDecl
	for _, d := range f.Decls {
		if gd, ok := d.(*ast.GenDecl); ok && gd.Tok == token.IMPORT {
			last = gd
		}
	}

	if last == nil {
		return nil, errors.New("routes file has no imports")
	}

	quoted := strconv.Quote(importPath)
	var at int
	var insertion string
	if last.Lparen.IsValid() {
		// Insert just before the closing parenthesis so the new path joins
		// the last group; gofmt sorts it into place.
		at = fset.Position(last.Rparen).Offset
		insertion = "\t" + quoted + "\n"
	} else {
		at = fset.Position(last.End()).Offset
		insertion = "\nimport " + quoted
	}

	return append(src[:at:at], append([]byte(insertion), src[at:]...)...), nil
}
