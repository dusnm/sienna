// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package generate

// Templates use [[ ]] delimiters; output Go is gofmt'ed afterwards.

const handlerTmpl = `package [[.Package]]

import (
	"net/http"

	"github.com/dusnm/sienna"
)
[[- if and .API (eq .Method "POST" "PUT" "PATCH")]]

// [[.Func]]Input is the request body of [[.Method]] [[.Route]].
type [[.Func]]Input struct {
	Name string ` + "`json:\"name\"`" + `
}

// Validate implements sienna.Validator.
func (in [[.Func]]Input) Validate() error {
	var v sienna.ValidationError
	if in.Name == "" {
		v.Add("/name", "is required")
	}

	return v.Err()
}
[[- end]]

// [[.Func]] handles [[.Method]] [[.Route]].
func [[.Func]]() sienna.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
[[- if .API]]
[[- if eq .Method "POST" "PUT" "PATCH"]]
		in, err := sienna.DecodeJSON[[ "[" ]][[.Func]]Input[[ "]" ]](r, 64<<10)
		if err != nil {
			return err
		}
[[- if eq .Method "POST"]]

		// TODO: create the resource.
		return sienna.Created(w, "", in)
[[- else]]

		// TODO: update the resource.
		return sienna.OK(w, in)
[[- end]]
[[- else if eq .Method "DELETE"]]
		// TODO: delete the resource.
		return sienna.NoContent(w)
[[- else]]
		// TODO: load the resource.
		return sienna.OK(w, map[string]string{"message": "[[.Func]] works"})
[[- end]]
[[- else]]
		// TODO: implement.
		return sienna.Text(w, http.StatusOK, "[[.Func]] works\n")
[[- end]]
	}
}
`

const handlerTestTmpl = `package [[.Package]]_test

import (
	"net/http"
	"net/http/httptest"
[[- if and .API (eq .Method "POST" "PUT" "PATCH")]]
	"strings"
[[- end]]
	"testing"

	"github.com/dusnm/sienna"

	"[[.Module]]/pkg/handlers/[[.Package]]"
)

func Test[[.Func]](t *testing.T) {
	r := sienna.New()
	r.[[.Register]]("[[.Path]]", [[.Package]].[[.Func]]())
[[- if and .API (eq .Method "POST" "PUT" "PATCH")]]

	req := httptest.NewRequest(http.Method[[.Register]], "[[.Path]]", strings.NewReader(` + "`" + `{"name":"x"}` + "`" + `))
	req.Header.Set("Content-Type", "application/json")
[[- else]]

	req := httptest.NewRequest(http.Method[[.Register]], "[[.Path]]", nil)
[[- end]]
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

[[- if and .API (eq .Method "DELETE")]]
	want := http.StatusNoContent
[[- else]]
	want := [[.Status]]
[[- end]]
	if rec.Code != want {
		t.Fatalf("status %d, want %d: %s", rec.Code, want, rec.Body.String())
	}
}
`

const pageTemplateTmpl = `{{template "base" .}}
{{define "title"}}[[.Name]]{{end}}
{{define "content"}}
<h1>[[.Name]]</h1>
<p>Edit templates/[[.Page]].</p>
{{end}}
`

const pageHandlerTmpl = `// Package [[.Package]] serves the [[.Route]] page.
package [[.Package]]

import (
	"net/http"

	"github.com/dusnm/sienna"
	"github.com/dusnm/sienna/render"
)

// Data is the template data of [[.Page]].
type Data struct{}

// Page renders [[.Page]].
func Page(pages *render.Renderer) sienna.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		return pages.Render(w, http.StatusOK, "[[.Page]]", Data{})
	}
}
`

const pageTestTmpl = `package [[.Package]]_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/dusnm/sienna"
	"github.com/dusnm/sienna/render"

	"[[.Module]]/pkg/handlers/[[.Package]]"
)

func TestPage(t *testing.T) {
	pages, err := render.New(os.DirFS("../../.."), render.Options{})
	if err != nil {
		t.Fatal(err)
	}

	r := sienna.New()
	r.Get("[[.Path]]", [[.Package]].Page(pages))

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "[[.Path]]", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}
`

const middlewareTmpl = `// Package mw holds application middleware.
package mw

import (
	"net/http"

	"github.com/dusnm/sienna"
)

// [[.Func]] is a middleware.
func [[.Func]]() sienna.Middleware {
	return func(next sienna.HandlerFunc) sienna.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) error {
			// TODO: before the handler. Return an error (e.g.
			// sienna.Forbidden("...")) to stop the request.

			err := next(w, r)

			// TODO: after the handler. err is the handler's error, not
			// yet written to the client.
			return err
		}
	}
}
`

const middlewareTestTmpl = `package mw_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dusnm/sienna"

	"[[.Module]]/pkg/mw"
)

func Test[[.Func]](t *testing.T) {
	r := sienna.New()
	r.Use(mw.[[.Func]]())
	r.Get("/", func(w http.ResponseWriter, _ *http.Request) error {
		return sienna.NoContent(w)
	})

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status %d", rec.Code)
	}
}
`

const authenticatorTmpl = `package identity

import (
	"net/http"

	"github.com/dusnm/sienna/auth"
)

// [[.Type]] authenticates requests. It implements auth.Authenticator and
// auth.Challenger.
type [[.Type]] struct{}

// New[[.Type]] creates the authenticator.
func New[[.Type]]() *[[.Type]] {
	return &[[.Type]]{}
}

// Authenticate implements auth.Authenticator.
//
// Return auth.ErrNoCredentials when the request carries no credentials of
// this kind, any other error for invalid credentials, or the principal.
func (a *[[.Type]]) Authenticate(r *http.Request) (auth.Principal, error) {
	// TODO: read and verify the credentials, e.g. r.Header.Get("X-API-Key").
	return nil, auth.ErrNoCredentials
}

// Challenge implements auth.Challenger: the WWW-Authenticate value sent
// with 401 responses.
func (a *[[.Type]]) Challenge() string {
	return ` + "`" + `[[.Type]] realm="app"` + "`" + `
}
`

const authenticatorTestTmpl = `package identity_test

import (
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/dusnm/sienna/auth"

	"[[.Module]]/pkg/identity"
)

func Test[[.Type]]Anonymous(t *testing.T) {
	_, err := identity.New[[.Type]]().Authenticate(httptest.NewRequest("GET", "/", nil))
	if !errors.Is(err, auth.ErrNoCredentials) {
		t.Fatalf("err = %v, want auth.ErrNoCredentials", err)
	}
}
`
