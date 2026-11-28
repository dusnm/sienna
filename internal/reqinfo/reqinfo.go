// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

// Package reqinfo holds the per-request state shared between the router
// and the framework's middleware packages.
//
// A single *Info is created by the router for every request and stored in
// the request context. It is mutable on purpose: inner middleware (for
// example authentication) can record facts that outer middleware (access
// and audit logging) read after the handler returns. A request is handled
// by a single goroutine, so no locking is needed.
package reqinfo

import (
	"context"
	"log/slog"
	"net/http"
	"net/netip"
)

type key struct{}

// Info is the per-request state.
type Info struct {
	// Set by the router.
	Logger       *slog.Logger
	ErrorHandler func(http.ResponseWriter, *http.Request, error)
	Method       string
	Path         string
	RemoteAddr   string

	// Set when a route matches.
	Pattern string
	Matched bool
	API     bool
	Err     error

	// Set by middleware.
	RequestID  string
	ClientIP   netip.Addr
	Principal  any
	Challenges []string
	Audit      any

	// Response state, maintained by the router's response writer.
	Status int
	Bytes  int64
	Wrote  bool

	// Scratch slot used by sienna.Adapt to carry errors through
	// standard library middleware.
	AdaptErr error
}

// With returns a context carrying info.
func With(ctx context.Context, info *Info) context.Context {
	return context.WithValue(ctx, key{}, info)
}

// From returns the request's Info. When the context was not created by a
// sienna router a detached, empty Info is returned so callers never have to
// nil-check; writes to it are simply lost.
func From(ctx context.Context) *Info {
	if info, ok := ctx.Value(key{}).(*Info); ok {
		return info
	}

	return &Info{Logger: slog.Default()}
}

// Lookup reports whether ctx carries an Info.
func Lookup(ctx context.Context) (*Info, bool) {
	info, ok := ctx.Value(key{}).(*Info)

	return info, ok
}
