// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package middleware_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dusnm/sienna"
	"github.com/dusnm/sienna/audit"
	"github.com/dusnm/sienna/middleware"
)

func newRouter(logw io.Writer, mw ...sienna.Middleware) *sienna.Router {
	r := sienna.New(sienna.WithLogger(slog.New(slog.NewTextHandler(logw, nil))))
	r.Use(mw...)
	r.API().Get("/ip", func(w http.ResponseWriter, req *http.Request) error {
		return sienna.Text(w, 200, sienna.ClientIP(req.Context()).String())
	})
	r.API().Get("/panic", func(http.ResponseWriter, *http.Request) error { panic("boom") })

	return r
}

func TestRealIP(t *testing.T) {
	trusted := middleware.MustParsePrefixes("10.0.0.0/8", "192.168.1.1")

	cases := []struct {
		name, remote, realIP, xff string
		status                    int
		want                      string
	}{
		{"direct, no proxies configured", "203.0.113.7:1234", "", "", 200, "203.0.113.7"},
		{"untrusted proxy", "203.0.113.7:1234", "1.2.3.4", "", 403, ""},
		{"x-real-ip", "10.1.2.3:1", "198.51.100.1", "", 200, "198.51.100.1"},
		{"xff rightmost untrusted", "192.168.1.1:1", "", "6.6.6.6, 198.51.100.2, 10.0.0.5", 200, "198.51.100.2"},
		{"mapped v4", "10.1.2.3:1", "::ffff:198.51.100.3", "", 200, "198.51.100.3"},
		{"proxy without headers", "10.1.2.3:1", "", "", 500, ""},
		{"unix socket", "@", "198.51.100.4", "", 200, "198.51.100.4"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var prefixes = trusted
			if strings.HasPrefix(c.name, "direct") {
				prefixes = nil
			}

			r := newRouter(io.Discard, middleware.RealIP(prefixes...))
			req := httptest.NewRequest("GET", "/ip", nil)
			req.RemoteAddr = c.remote
			if c.realIP != "" {
				req.Header.Set("X-Real-IP", c.realIP)
			}

			if c.xff != "" {
				req.Header.Set("X-Forwarded-For", c.xff)
			}

			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != c.status {
				t.Fatalf("status %d, want %d (%s)", rec.Code, c.status, rec.Body.String())
			}

			if c.want != "" && rec.Body.String() != c.want {
				t.Fatalf("ip %q, want %q", rec.Body.String(), c.want)
			}
		})
	}
}

func TestRecoverAccessLogAndAudit(t *testing.T) {
	var logs bytes.Buffer
	var events []audit.Event
	sink := audit.SinkFunc(func(_ context.Context, e audit.Event) { events = append(events, e) })

	r := newRouter(&logs,
		middleware.Recover(),
		middleware.RequestID(""),
		audit.Middleware(sink),
		middleware.AccessLog(nil),
	)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("GET", "/panic", nil))

	if rec.Code != 500 || rec.Header().Get(middleware.RequestIDHeader) == "" {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}

	if strings.Contains(rec.Body.String(), "boom") {
		t.Fatalf("panic value leaked: %s", rec.Body.String())
	}

	if !strings.Contains(logs.String(), `msg="http request"`) || !strings.Contains(logs.String(), "status=500") {
		t.Fatalf("access log missing:\n%s", logs.String())
	}

	if len(events) != 1 || events[0].Action != "http.server_error" || events[0].Status != 500 {
		t.Fatalf("audit events %+v", events)
	}
}

func TestRequestIDTrustedHeader(t *testing.T) {
	r := newRouter(io.Discard, middleware.RequestID("X-Request-ID"))

	req := httptest.NewRequest("GET", "/ip", nil)
	req.Header.Set("X-Request-ID", "abc-123")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Header().Get("X-Request-ID") != "abc-123" {
		t.Fatalf("got %q", rec.Header().Get("X-Request-ID"))
	}

	req.Header.Set("X-Request-ID", "bad id\n")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if got := rec.Header().Get("X-Request-ID"); got == "" || strings.Contains(got, " ") {
		t.Fatalf("invalid id accepted: %q", got)
	}
}

func TestBodyLimitAndCSRF(t *testing.T) {
	csrf, err := middleware.CSRF()
	if err != nil {
		t.Fatal(err)
	}

	r := sienna.New(sienna.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
	r.Use(csrf, middleware.BodyLimit(8))
	r.API().Post("/f", func(w http.ResponseWriter, req *http.Request) error {
		_, err := io.ReadAll(req.Body)
		if err != nil {
			return err
		}

		return sienna.NoContent(w)
	})

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("POST", "/f", strings.NewReader("0123456789")))
	if rec.Code != 413 {
		t.Fatalf("body limit: %d", rec.Code)
	}

	req := httptest.NewRequest("POST", "/f", strings.NewReader("x"))
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("csrf: %d", rec.Code)
	}
}
