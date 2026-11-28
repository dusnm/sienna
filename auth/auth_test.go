// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package auth_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dusnm/sienna"
	"github.com/dusnm/sienna/audit"
	"github.com/dusnm/sienna/auth"
)

type user struct {
	name  string
	roles []string
}

func (u user) PrincipalID() string { return u.name }

func (u user) HasRole(r string) bool {
	for _, x := range u.roles {
		if x == r {
			return true
		}
	}

	return false
}

type tokenAuth struct{}

func (tokenAuth) Authenticate(r *http.Request) (auth.Principal, error) {
	switch r.Header.Get("Authorization") {
	case "":
		return nil, auth.ErrNoCredentials
	case "Bearer admin":
		return user{name: "alice", roles: []string{"admin"}}, nil
	case "Bearer user":
		return user{name: "bob"}, nil
	default:
		return nil, errors.New("bad token")
	}
}

func (tokenAuth) Challenge() string { return `Bearer realm="test"` }

type recorder struct{ events []audit.Event }

func (r *recorder) Write(_ context.Context, e audit.Event) { r.events = append(r.events, e) }

func (r *recorder) actions() string {
	var s []string
	for _, e := range r.events {
		s = append(s, e.Action+":"+string(e.Outcome)+":"+e.Actor)
	}

	return strings.Join(s, ",")
}

func setup() (*sienna.Router, *recorder) {
	rec := &recorder{}
	r := sienna.New(sienna.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
	r.Use(audit.Middleware(rec), auth.Identify(tokenAuth{}))

	ok := func(w http.ResponseWriter, req *http.Request) error {
		u, _ := auth.From[user](req.Context())
		return sienna.Text(w, 200, u.name)
	}

	api := r.Group("/api").API()
	api.Get("/me", ok, auth.Require())
	api.Delete("/x", ok, audit.Action("x.delete"), auth.Require(auth.Roles("admin")))

	r.Get("/page", ok, auth.Require(auth.RedirectTo("/login")))
	r.Get("/login", ok, auth.Guest("/page"))

	return r, rec
}

func call(h http.Handler, method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", token)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

func TestRequire(t *testing.T) {
	r, events := setup()

	rec := call(r, "GET", "/api/me", "")
	if rec.Code != 401 || rec.Header().Get("WWW-Authenticate") != `Bearer realm="test"` {
		t.Fatalf("anon: %d %v", rec.Code, rec.Header())
	}

	if rec := call(r, "GET", "/api/me", "Bearer user"); rec.Code != 200 || rec.Body.String() != "bob" {
		t.Fatalf("user: %d %s", rec.Code, rec.Body.String())
	}

	if rec := call(r, "GET", "/api/me", "Bearer forged"); rec.Code != 401 {
		t.Fatalf("invalid token: %d", rec.Code)
	}

	if rec := call(r, "DELETE", "/api/x", "Bearer user"); rec.Code != 403 {
		t.Fatalf("forbidden: %d", rec.Code)
	}

	if rec := call(r, "DELETE", "/api/x", "Bearer admin"); rec.Code != 200 {
		t.Fatalf("admin: %d", rec.Code)
	}

	want := "auth.unauthenticated:denied:," +
		"auth.invalid_credentials:failure:,auth.unauthenticated:denied:," +
		"auth.forbidden:denied:bob,x.delete:denied:bob," +
		"x.delete:success:alice"
	if got := events.actions(); got != want {
		t.Fatalf("audit\n got %s\nwant %s", got, want)
	}
}

func TestRedirects(t *testing.T) {
	r, _ := setup()

	if rec := call(r, "GET", "/page", ""); rec.Code != 302 || rec.Header().Get("Location") != "/login" {
		t.Fatalf("require redirect: %d %s", rec.Code, rec.Header().Get("Location"))
	}

	if rec := call(r, "GET", "/login", "Bearer user"); rec.Code != 302 || rec.Header().Get("Location") != "/page" {
		t.Fatalf("guest redirect: %d", rec.Code)
	}

	if rec := call(r, "GET", "/login", ""); rec.Code != 200 {
		t.Fatalf("guest anon: %d", rec.Code)
	}
}
