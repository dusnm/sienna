// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package generate

import (
	"strings"
	"testing"
)

const routesSrc = `package app

import (
	"github.com/dusnm/sienna"

	"example.com/x/pkg/handlers/home"
)

func New() *sienna.Router {
	r := sienna.New()
	r.Get("/", home.Index())
	// sienna:routes
	return r
}
`

func TestInsertRoute(t *testing.T) {
	out, ok, err := InsertRoute([]byte(routesSrc), WebMarker, `r.Get("/a", about.Page())`, "example.com/x/pkg/handlers/about")
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}

	s := string(out)
	if !strings.Contains(s, "\t\"example.com/x/pkg/handlers/about\"\n\t\"example.com/x/pkg/handlers/home\"") {
		t.Errorf("import not sorted into the module group:\n%s", s)
	}

	if !strings.Contains(s, "\tr.Get(\"/a\", about.Page())\n\t// sienna:routes") {
		t.Errorf("route not inserted above marker:\n%s", s)
	}

	// Already imported: the import is not duplicated.
	out2, _, err := InsertRoute(out, WebMarker, `r.Get("/b", about.Other())`, "example.com/x/pkg/handlers/about")
	if err != nil || strings.Count(string(out2), "handlers/about\"") != 1 {
		t.Fatalf("duplicate import or error %v:\n%s", err, out2)
	}
}

func TestInsertRouteWithoutMarker(t *testing.T) {
	src := strings.Replace(routesSrc, "\t// sienna:routes\n", "", 1)
	out, ok, err := InsertRoute([]byte(src), WebMarker, "x()", "p")
	if err != nil || ok || string(out) != src {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

func TestInsertRouteSingleImport(t *testing.T) {
	src := "package app\n\nimport \"fmt\"\n\nfunc f() {\n\tfmt.Println()\n\t// sienna:routes\n}\n"
	out, ok, err := InsertRoute([]byte(src), WebMarker, "x.Y()", "example.com/x")
	if err != nil || !ok || !strings.Contains(string(out), `"example.com/x"`) {
		t.Fatalf("ok=%v err=%v\n%s", ok, err, out)
	}
}
