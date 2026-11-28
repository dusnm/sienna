// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package render_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/dusnm/sienna"
	"github.com/dusnm/sienna/render"
)

func fsys() fstest.MapFS {
	return fstest.MapFS{
		"templates/layouts/base.html": {Data: []byte(`{{define "base"}}<main>{{block "content" .}}default{{end}}</main>{{end}}`)},
		"templates/partials/hi.html":  {Data: []byte(`{{define "hi"}}hi {{.}}{{end}}`)},
		"templates/index.html":        {Data: []byte(`{{template "base" .}}{{define "content"}}{{template "hi" .Name}}{{end}}`)},
		"templates/other.html":        {Data: []byte(`{{template "base" .}}`)},
		"templates/broken.html":       {Data: []byte(`{{.Missing.Field}}`)},
	}
}

func TestRenderPagesOverrideBlocksIndependently(t *testing.T) {
	r, err := render.New(fsys(), render.Options{})
	if err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	if err := r.Render(rec, http.StatusCreated, "index.html", map[string]string{"Name": "you"}); err != nil {
		t.Fatal(err)
	}

	if rec.Code != 201 || rec.Body.String() != "<main>hi you</main>" {
		t.Fatalf("%d %q", rec.Code, rec.Body.String())
	}

	// other.html must not see index.html's "content" override.
	rec = httptest.NewRecorder()
	if err := r.Render(rec, 200, "other.html", nil); err != nil {
		t.Fatal(err)
	}

	if rec.Body.String() != "<main>default</main>" {
		t.Fatalf("other: %q", rec.Body.String())
	}
}

func TestRenderErrorsWriteNothing(t *testing.T) {
	r, err := render.New(fsys(), render.Options{})
	if err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	err = r.Render(rec, 200, "broken.html", map[string]any{"Missing": 1})
	if sienna.StatusOf(err) != 500 || rec.Body.Len() != 0 || rec.Code != 200 || rec.Result().Header.Get("Content-Type") != "" {
		t.Fatalf("err=%v body=%q", err, rec.Body.String())
	}

	err = r.Render(httptest.NewRecorder(), 200, "nope.html", nil)
	if !errors.Is(err, render.ErrUnknownPage) {
		t.Fatalf("unknown page: %v", err)
	}
}

func TestParseErrorIsReturned(t *testing.T) {
	f := fsys()
	f["templates/bad.html"] = &fstest.MapFile{Data: []byte(`{{if}}`)}

	if _, err := render.New(f, render.Options{}); err == nil || !strings.Contains(err.Error(), "bad.html") {
		t.Fatalf("expected parse error, got %v", err)
	}
}
