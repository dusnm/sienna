// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

// Package render renders html/template pages with explicit status codes.
//
// Templates are organised as pages plus shared templates (layouts and
// partials). Every page is parsed on top of a fresh copy of the shared
// templates once, at construction time, so a page can override blocks
// defined by a layout and rendering does no parsing.
//
//	templates/
//	  layouts/base.html     shared, e.g. {{define "base"}}...{{block "content" .}}{{end}}...{{end}}
//	  partials/header.html  shared
//	  index.html            page: {{template "base" .}}{{define "content"}}...{{end}}
//	  error.html            page
//
// A page is executed by its file name ("index.html").
package render

import (
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/dusnm/sienna"
)

// Options configures a Renderer.
type Options struct {
	// Dir is the directory holding the page templates. Defaults to
	// "templates".
	Dir string
	// Ext is the template file extension. Defaults to ".html".
	Ext string
	// Shared lists glob patterns, relative to the file system root, of
	// templates made available to every page. Defaults to
	// Dir/layouts/*Ext and Dir/partials/*Ext. Patterns that match nothing
	// are ignored.
	Shared []string
	// Funcs are template functions available to all templates.
	Funcs template.FuncMap
	// Reload re-parses templates on every render. Use it in development
	// with an os.DirFS to pick up template edits without restarting.
	Reload bool
}

// Renderer renders HTML pages.
type Renderer struct {
	fsys  fs.FS
	opts  Options
	pages map[string]*template.Template
}

// ErrUnknownPage is returned when rendering a page that does not exist.
var ErrUnknownPage = errors.New("render: unknown page")

// New parses all templates in fsys. Parse errors are returned rather than
// causing a panic.
func New(fsys fs.FS, opts Options) (*Renderer, error) {
	if opts.Dir == "" {
		opts.Dir = "templates"
	}

	if opts.Ext == "" {
		opts.Ext = ".html"
	}

	if opts.Shared == nil {
		opts.Shared = []string{
			path.Join(opts.Dir, "layouts", "*"+opts.Ext),
			path.Join(opts.Dir, "partials", "*"+opts.Ext),
		}
	}

	r := &Renderer{fsys: fsys, opts: opts}
	pages, err := r.parse()
	if err != nil {
		return nil, err
	}

	r.pages = pages

	return r, nil
}

func (r *Renderer) parse() (map[string]*template.Template, error) {
	var shared []string
	seen := map[string]bool{}
	for _, pattern := range r.opts.Shared {
		matches, err := fs.Glob(r.fsys, pattern)
		if err != nil {
			return nil, fmt.Errorf("render: shared pattern %q: %w", pattern, err)
		}

		for _, m := range matches {
			if !seen[m] {
				seen[m] = true
				shared = append(shared, m)
			}
		}
	}

	base := template.New("").Funcs(r.opts.Funcs)
	if len(shared) != 0 {
		var err error
		if base, err = base.ParseFS(r.fsys, shared...); err != nil {
			return nil, fmt.Errorf("render: parsing shared templates: %w", err)
		}
	}

	entries, err := fs.ReadDir(r.fsys, r.opts.Dir)
	if err != nil {
		return nil, fmt.Errorf("render: reading %q: %w", r.opts.Dir, err)
	}

	pages := make(map[string]*template.Template, len(entries))
	for _, e := range entries {
		file := path.Join(r.opts.Dir, e.Name())
		if e.IsDir() || !strings.HasSuffix(e.Name(), r.opts.Ext) || seen[file] {
			continue
		}

		t, err := base.Clone()
		if err != nil {
			return nil, fmt.Errorf("render: cloning shared templates: %w", err)
		}

		if t, err = t.ParseFS(r.fsys, file); err != nil {
			return nil, fmt.Errorf("render: parsing page %q: %w", file, err)
		}

		pages[e.Name()] = t
	}

	return pages, nil
}

// Has reports whether page exists.
func (r *Renderer) Has(page string) bool {
	_, ok := r.pages[page]

	return ok
}

// Render executes page with data and writes it with the given status. The
// page is rendered into a buffer first, so a template error results in an
// error (and a proper 500 from the error handler) rather than a partially
// written page.
func (r *Renderer) Render(w http.ResponseWriter, status int, page string, data any) error {
	pages := r.pages
	if r.opts.Reload {
		var err error
		if pages, err = r.parse(); err != nil {
			return sienna.Internal(err)
		}
	}

	t, ok := pages[page]
	if !ok {
		return sienna.Internal(fmt.Errorf("%w: %q", ErrUnknownPage, page))
	}

	buf := sienna.GetBuffer()
	defer sienna.PutBuffer(buf)

	if err := t.ExecuteTemplate(buf, page, data); err != nil {
		return sienna.Internal(fmt.Errorf("render: executing %q: %w", page, err))
	}

	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(buf.Len()))
	w.WriteHeader(status)
	_, err := w.Write(buf.Bytes())

	return err
}

// Page returns a handler that renders page with fixed data and status,
// for pages that need no handler logic.
func (r *Renderer) Page(page string, status int, data any) sienna.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) error {
		return r.Render(w, status, page, data)
	}
}
