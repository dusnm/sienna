// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

// Package generate implements `sienna new`: handlers, pages, middleware
// and authenticators for an existing project.
package generate

import (
	"bytes"
	"errors"
	"fmt"
	"go/format"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"text/template"

	"github.com/dusnm/sienna/cmd/sienna/internal/project"
)

// Kinds of generated code.
const (
	KindHandler       = "handler"
	KindPage          = "page"
	KindMiddleware    = "middleware"
	KindAuthenticator = "authenticator"
)

// Kinds lists the supported kinds.
var Kinds = []string{KindHandler, KindPage, KindMiddleware, KindAuthenticator}

// Route markers in pkg/app/routes.go.
const (
	RoutesFile    = "pkg/app/routes.go"
	WebMarker     = "// sienna:routes"
	APIMarker     = "// sienna:api-routes"
	defaultMethod = "GET"
)

// Options configures New.
type Options struct {
	Project *project.Project
	Kind    string
	Name    string
	Method  string
	Path    string
	API     bool
	Force   bool
	Log     func(format string, args ...any)
}

type tmplData struct {
	Module   string
	Package  string
	Func     string
	Type     string
	Method   string
	Register string
	Path     string
	Route    string
	API      bool
	Page     string
	Status   string
	Name     string
}

// New generates code of the given kind.
func New(o Options) error {
	if o.Log == nil {
		o.Log = func(string, ...any) {}
	}

	switch o.Kind {
	case KindHandler:
		return newHandler(o)
	case KindPage:
		return newPage(o)
	case KindMiddleware:
		return newMiddleware(o)
	case KindAuthenticator:
		return newAuthenticator(o)
	default:
		return fmt.Errorf("unknown kind %q: use one of %s", o.Kind, strings.Join(Kinds, ", "))
	}
}

func newHandler(o Options) error {
	if o.API && !o.Project.HasAPI() {
		return errors.New("--api requires a project with an API (kind api or full)")
	}

	if !o.API && !o.Project.HasWeb() {
		// API-only projects get API handlers by default.
		o.API = true
	}

	segs := strings.Split(o.Name, "/")
	for _, s := range segs[:len(segs)-1] {
		if err := project.ValidPackage(s); err != nil {
			return err
		}
	}

	last := segs[len(segs)-1]
	if err := project.ValidIdent(last); err != nil {
		return err
	}

	pkgSegs, fn := segs[:len(segs)-1], project.Camel(last)
	if len(segs) == 1 {
		if err := project.ValidPackage(last); err != nil {
			return err
		}

		pkgSegs, fn = segs, "Index"
	}

	method := strings.ToUpper(o.Method)
	if method == "" {
		method = defaultMethod
	}

	if !slices.Contains([]string{"GET", "POST", "PUT", "PATCH", "DELETE"}, method) {
		return fmt.Errorf("unsupported method %q", o.Method)
	}

	routePath := o.Path
	if routePath == "" {
		routePath = "/" + strings.ReplaceAll(o.Name, "_", "-")
	}

	if !strings.HasPrefix(routePath, "/") {
		return fmt.Errorf("path %q must start with /", routePath)
	}

	d := tmplData{
		Module:   o.Project.Module,
		Package:  pkgSegs[len(pkgSegs)-1],
		Func:     fn,
		Method:   method,
		Register: project.Camel(strings.ToLower(method)),
		Path:     routePath,
		API:      o.API,
		Status:   "http.StatusOK",
	}

	if o.API && method == "POST" {
		d.Status = "http.StatusCreated"
	}

	d.Route = routePath
	if o.API {
		d.Route = "/api/v1" + routePath
	}

	dir := path.Join(append([]string{"pkg", "handlers"}, pkgSegs...)...)
	file := strings.ToLower(fn)
	if len(segs) == 1 {
		file = last
	}

	files := map[string]string{
		path.Join(dir, file+".go"):      handlerTmpl,
		path.Join(dir, file+"_test.go"): handlerTestTmpl,
	}

	if err := write(o, files, d); err != nil {
		return err
	}

	recv, marker := "r", WebMarker
	if o.API {
		recv, marker = "api", APIMarker
	}

	line := fmt.Sprintf("%s.%s(%q, %s.%s())", recv, d.Register, routePath, d.Package, fn)

	return wire(o, marker, line, o.Project.Module+"/"+dir)
}

func newPage(o Options) error {
	if !o.Project.HasWeb() {
		return errors.New("pages need a project with HTML (kind web or full)")
	}

	if err := project.ValidPackage(o.Name); err != nil {
		return err
	}

	routePath := o.Path
	if routePath == "" {
		routePath = "/" + o.Name
	}

	d := tmplData{
		Module:  o.Project.Module,
		Package: o.Name,
		Func:    "Page",
		Page:    o.Name + ".html",
		Path:    routePath,
		Route:   routePath,
		Name:    o.Name,
	}

	dir := path.Join("pkg", "handlers", o.Name)
	files := map[string]string{
		path.Join("templates", d.Page):    pageTemplateTmpl,
		path.Join(dir, o.Name+".go"):      pageHandlerTmpl,
		path.Join(dir, o.Name+"_test.go"): pageTestTmpl,
	}

	if err := write(o, files, d); err != nil {
		return err
	}

	line := fmt.Sprintf("r.Get(%q, %s.Page(pages))", routePath, o.Name)

	return wire(o, WebMarker, line, o.Project.Module+"/"+dir)
}

func newMiddleware(o Options) error {
	if err := project.ValidIdent(o.Name); err != nil {
		return err
	}

	d := tmplData{Module: o.Project.Module, Package: "mw", Func: project.Camel(o.Name), Name: o.Name}
	files := map[string]string{
		path.Join("pkg", "mw", o.Name+".go"):      middlewareTmpl,
		path.Join("pkg", "mw", o.Name+"_test.go"): middlewareTestTmpl,
	}

	if err := write(o, files, d); err != nil {
		return err
	}

	o.Log("add it to the stack in %s:\n\n\timport \"%s/pkg/mw\"\n\n\tr.Use(..., mw.%s())  // global\n\tr.Get(\"/x\", h, mw.%s())  // per route\n",
		RoutesFile, o.Project.Module, d.Func, d.Func)

	return nil
}

func newAuthenticator(o Options) error {
	if err := project.ValidIdent(o.Name); err != nil {
		return err
	}

	d := tmplData{Module: o.Project.Module, Package: "identity", Type: project.Camel(o.Name), Name: o.Name}
	files := map[string]string{
		path.Join("pkg", "identity", o.Name+".go"):      authenticatorTmpl,
		path.Join("pkg", "identity", o.Name+"_test.go"): authenticatorTestTmpl,
	}

	if err := write(o, files, d); err != nil {
		return err
	}

	o.Log("register it in %s:\n\n\tauth.Identify(..., identity.New%s())\n", RoutesFile, d.Type)

	return nil
}

// write renders and writes files, refusing to overwrite unless Force.
func write(o Options, files map[string]string, d tmplData) error {
	rendered := map[string][]byte{}
	for name, src := range files {
		t, err := template.New(name).Delims("[[", "]]").Option("missingkey=error").Parse(src)
		if err != nil {
			return fmt.Errorf("template %s: %w", name, err)
		}

		var buf bytes.Buffer
		if err := t.Execute(&buf, d); err != nil {
			return fmt.Errorf("template %s: %w", name, err)
		}

		content := buf.Bytes()
		if strings.HasSuffix(name, ".go") {
			if content, err = format.Source(content); err != nil {
				return fmt.Errorf("formatting %s: %w", name, err)
			}
		}

		dst := filepath.Join(o.Project.Root, filepath.FromSlash(name))
		if _, err := os.Stat(dst); err == nil && !o.Force {
			return fmt.Errorf("%s already exists (use --force to overwrite)", name)
		}

		rendered[dst] = content
	}

	names := make([]string, 0, len(rendered))
	for dst := range rendered {
		names = append(names, dst)
	}

	slices.Sort(names)
	for _, dst := range names {
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}

		if err := os.WriteFile(dst, rendered[dst], 0o644); err != nil {
			return err
		}

		rel, _ := filepath.Rel(o.Project.Root, dst)
		o.Log("created %s", rel)
	}

	return nil
}

// wire inserts the route into pkg/app/routes.go, or prints it when the
// marker is missing.
func wire(o Options, marker, line, importPath string) error {
	file := filepath.Join(o.Project.Root, filepath.FromSlash(RoutesFile))
	src, err := os.ReadFile(file)
	if err != nil {
		return err
	}

	out, ok, err := InsertRoute(src, marker, line, importPath)
	if err != nil {
		return err
	}

	if !ok {
		o.Log("marker %q not found in %s; add the route yourself:\n\n\timport %q\n\n\t%s\n", marker, RoutesFile, importPath, line)
		return nil
	}

	if err := os.WriteFile(file, out, 0o644); err != nil {
		return err
	}

	o.Log("updated %s: %s", RoutesFile, line)

	return nil
}
