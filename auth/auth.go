// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

// Package auth provides pluggable, per-route authentication.
//
// The application implements Authenticator (session cookie, bearer token,
// API key, ...). Identify runs the authenticators for every request and
// stores the resulting Principal; it never rejects requests. Routes then
// opt into protection with Require:
//
//	r.Use(auth.Identify(sessions, apiKeys))
//
//	r.Get("/manage", manage, auth.Require(auth.RedirectTo("/auth")))
//	api.Delete("/members/{id}", remove, auth.Require(auth.Roles("admin")))
//
//	func manage(w http.ResponseWriter, r *http.Request) error {
//		staff, _ := auth.From[*models.Staff](r.Context())
//		...
//	}
package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/dusnm/sienna"
	"github.com/dusnm/sienna/audit"
	"github.com/dusnm/sienna/internal/reqinfo"
)

// ErrNoCredentials is returned by an Authenticator when the request
// carries no credentials for it. The next authenticator is tried.
var ErrNoCredentials = errors.New("auth: no credentials")

// Principal is an authenticated identity.
type Principal interface {
	// PrincipalID identifies the principal in logs and audit events.
	PrincipalID() string
}

// RoleHolder is implemented by principals that have roles. It enables
// the Roles option.
type RoleHolder interface {
	HasRole(role string) bool
}

// Authenticator resolves the principal of a request.
//
// It returns ErrNoCredentials when the request has no credentials it
// understands. Any other error means credentials were present but invalid
// (expired token, unknown user, ...); the request then continues
// anonymously and an auth.invalid_credentials audit event is recorded.
type Authenticator interface {
	Authenticate(r *http.Request) (Principal, error)
}

// AuthenticatorFunc adapts a function to an Authenticator.
type AuthenticatorFunc func(*http.Request) (Principal, error)

// Authenticate implements Authenticator.
func (f AuthenticatorFunc) Authenticate(r *http.Request) (Principal, error) { return f(r) }

// Challenger is optionally implemented by authenticators to provide a
// WWW-Authenticate challenge (e.g. `Bearer realm="api"`) for 401
// responses.
type Challenger interface {
	Challenge() string
}

// Identify tries each authenticator in order and stores the first
// principal found. It never rejects a request; use Require for that.
func Identify(authenticators ...Authenticator) sienna.Middleware {
	var challenges []string
	for _, a := range authenticators {
		if c, ok := a.(Challenger); ok {
			challenges = append(challenges, c.Challenge())
		}
	}

	return func(next sienna.HandlerFunc) sienna.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) error {
			info := reqinfo.From(r.Context())
			info.Challenges = challenges

			for _, a := range authenticators {
				p, err := a.Authenticate(r)
				if errors.Is(err, ErrNoCredentials) {
					continue
				}

				if err != nil {
					info.Logger.LogAttrs(
						r.Context(),
						slog.LevelWarn,
						"invalid credentials",
						slog.String("path", r.URL.Path),
						slog.Any("error", err),
					)
					audit.Record(r.Context(), "auth.invalid_credentials", audit.Failure, "invalid credentials")

					break
				}

				if p != nil {
					info.Principal = p
					break
				}
			}

			return next(w, r)
		}
	}
}

// From returns the request's principal as a T.
func From[T Principal](ctx context.Context) (T, bool) {
	p, ok := reqinfo.From(ctx).Principal.(T)

	return p, ok
}

// Current returns the request's principal, or nil.
func Current(ctx context.Context) Principal {
	p, _ := reqinfo.From(ctx).Principal.(Principal)

	return p
}

// SetPrincipal sets (or, with nil, clears) the principal of the current
// request, e.g. right after a successful login or in a custom multi-step
// authentication middleware. Outer middleware such as access and audit
// logging see the change.
func SetPrincipal(ctx context.Context, p Principal) {
	if p == nil {
		reqinfo.From(ctx).Principal = nil
		return
	}

	reqinfo.From(ctx).Principal = p
}

type requireConfig struct {
	redirect string
	checks   []func(Principal) bool
}

// Option configures Require.
type Option func(*requireConfig)

// RedirectTo makes Require redirect anonymous requests to url instead of
// returning 401. Use it for HTML routes.
func RedirectTo(url string) Option {
	return func(c *requireConfig) { c.redirect = url }
}

// Allow adds an authorization check. Principals for which fn returns
// false get 403.
func Allow(fn func(Principal) bool) Option {
	return func(c *requireConfig) { c.checks = append(c.checks, fn) }
}

// Roles requires the principal to implement RoleHolder and have at least
// one of the given roles.
func Roles(roles ...string) Option {
	return Allow(func(p Principal) bool {
		rh, ok := p.(RoleHolder)
		if !ok {
			return false
		}

		for _, role := range roles {
			if rh.HasRole(role) {
				return true
			}
		}

		return false
	})
}

// Require rejects anonymous requests with 401 (or a redirect, see
// RedirectTo) and principals failing any Allow/Roles check with 403.
// Both cases are recorded as denied audit events.
func Require(opts ...Option) sienna.Middleware {
	var cfg requireConfig
	for _, o := range opts {
		o(&cfg)
	}

	return func(next sienna.HandlerFunc) sienna.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) error {
			p := Current(r.Context())
			if p == nil {
				audit.Record(r.Context(), "auth.unauthenticated", audit.Denied, "authentication required")

				if cfg.redirect != "" {
					return sienna.Redirect(w, r, cfg.redirect, redirectStatus(r))
				}

				return sienna.Unauthorized("Authentication is required.").WithCode("unauthenticated")
			}

			for _, check := range cfg.checks {
				if !check(p) {
					audit.Record(r.Context(), "auth.forbidden", audit.Denied, "insufficient permissions")

					return sienna.Forbidden("You are not allowed to access this resource.").
						WithCode("forbidden")
				}
			}

			return next(w, r)
		}
	}
}

// Guest only allows anonymous requests; authenticated ones are redirected
// to url. Use it on login and sign-up pages.
func Guest(url string) sienna.Middleware {
	return func(next sienna.HandlerFunc) sienna.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) error {
			if Current(r.Context()) != nil {
				return sienna.Redirect(w, r, url, redirectStatus(r))
			}

			return next(w, r)
		}
	}
}

// redirectStatus uses 303 for non-GET requests so browsers follow up with
// a GET.
func redirectStatus(r *http.Request) int {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return http.StatusFound
	}

	return http.StatusSeeOther
}
