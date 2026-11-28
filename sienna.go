// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

// Package sienna is a small HTTP framework built on net/http.
//
// Handlers return errors instead of writing error responses themselves:
//
//	func show(w http.ResponseWriter, r *http.Request) error {
//		m, err := repo.Get(r.Context(), r.PathValue("id"))
//		if err != nil {
//			return sienna.Internal(err)
//		}
//		if m == nil {
//			return sienna.NotFound("member not found")
//		}
//		return sienna.OK(w, m)
//	}
//
// Returned errors are turned into RFC 9457 problem responses (JSON) or an
// HTML error page, with the correct status code, by a single ErrorHandler.
package sienna

import (
	"context"
	"log/slog"
	"net/http"
	"net/netip"

	"github.com/dusnm/sienna/internal/reqinfo"
)

type (
	// HandlerFunc is an HTTP handler that may fail. A non-nil error is
	// passed to the router's ErrorHandler, which writes the response.
	HandlerFunc func(http.ResponseWriter, *http.Request) error

	// Middleware wraps a HandlerFunc.
	Middleware func(HandlerFunc) HandlerFunc
)

// Chain composes middleware in declaration order: the first middleware is
// the outermost one and therefore runs first.
func Chain(mw ...Middleware) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		for i := len(mw) - 1; i >= 0; i-- {
			next = mw[i](next)
		}

		return next
	}
}

// Adapt turns standard library style middleware into a sienna Middleware.
// Errors returned by the wrapped handler are carried through the standard
// middleware and returned as usual.
func Adapt(std func(http.Handler) http.Handler) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		h := std(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqinfo.From(r.Context()).AdaptErr = next(w, r)
		}))

		return func(w http.ResponseWriter, r *http.Request) error {
			info := reqinfo.From(r.Context())
			h.ServeHTTP(w, r)
			err := info.AdaptErr
			info.AdaptErr = nil

			return err
		}
	}
}

// RequestID returns the request ID set by middleware.RequestID, if any.
func RequestID(ctx context.Context) string {
	return reqinfo.From(ctx).RequestID
}

// ClientIP returns the client address resolved by middleware.RealIP. The
// zero netip.Addr is returned when RealIP is not in use.
func ClientIP(ctx context.Context) netip.Addr {
	return reqinfo.From(ctx).ClientIP
}

// Logger returns the router's logger.
func Logger(ctx context.Context) *slog.Logger {
	return reqinfo.From(ctx).Logger
}

// RoutePattern returns the pattern of the matched route, e.g.
// "GET /members/{id}", or "" when no route matched.
func RoutePattern(ctx context.Context) string {
	return reqinfo.From(ctx).Pattern
}

// ResponseStatus returns the status code written so far and whether
// anything has been written to the client yet.
func ResponseStatus(ctx context.Context) (status int, written bool) {
	info := reqinfo.From(ctx)

	return info.Status, info.Wrote
}

// ResponseSize returns the number of body bytes written so far.
func ResponseSize(ctx context.Context) int64 {
	return reqinfo.From(ctx).Bytes
}

// HandleError writes err using the router's ErrorHandler. Middleware that
// needs to know the final status (such as access logging) calls this and
// then returns nil.
func HandleError(w http.ResponseWriter, r *http.Request, err error) {
	if err == nil {
		return
	}

	info := reqinfo.From(r.Context())
	if info.ErrorHandler == nil {
		newDefaultErrorHandler(&config{logger: info.Logger}).Handle(w, r, err)
		return
	}

	info.ErrorHandler(w, r, err)
}

// responseWriter records the response status and size into the request
// info so that middleware can inspect them.
type responseWriter struct {
	http.ResponseWriter
	info *reqinfo.Info
}

func (rw *responseWriter) WriteHeader(status int) {
	if !rw.info.Wrote {
		// 1xx responses are informational and don't start the response.
		if status >= 200 {
			rw.info.Wrote = true
		}
		rw.info.Status = status
	}

	rw.ResponseWriter.WriteHeader(status)
}

func (rw *responseWriter) Write(p []byte) (int, error) {
	if !rw.info.Wrote {
		rw.info.Wrote = true
		rw.info.Status = http.StatusOK
	}

	n, err := rw.ResponseWriter.Write(p)
	rw.info.Bytes += int64(n)

	return n, err
}

// Unwrap allows http.ResponseController to reach the underlying writer.
func (rw *responseWriter) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

// Flush implements http.Flusher.
func (rw *responseWriter) Flush() {
	if !rw.info.Wrote {
		rw.info.Wrote = true
		rw.info.Status = http.StatusOK
	}

	_ = http.NewResponseController(rw.ResponseWriter).Flush()
}
