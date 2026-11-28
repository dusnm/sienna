// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package middleware

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/dusnm/sienna"
	"github.com/dusnm/sienna/internal/reqinfo"
)

// AccessLog logs one line per request with method, route, path, status,
// size, duration, client IP, request ID and principal. 5xx responses are
// logged at error level, 4xx at warn, everything else at info.
//
// It handles errors returned by inner handlers itself (so it can log the
// final status) and returns nil. A nil logger means the router's logger.
func AccessLog(logger *slog.Logger) sienna.Middleware {
	return func(next sienna.HandlerFunc) sienna.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) error {
			start := time.Now()
			info := reqinfo.From(r.Context())

			defer func() {
				// Log panicking requests as 500s, then re-panic so an
				// outer middleware.Recover writes the response.
				if v := recover(); v != nil {
					logRequest(r, logger, info, http.StatusInternalServerError, start)
					panic(v)
				}
			}()

			if err := next(w, r); err != nil {
				sienna.HandleError(w, r, err)
			}

			status := info.Status
			if status == 0 {
				status = sienna.StatusClientClosedRequest
				if r.Context().Err() == nil {
					status = http.StatusOK
				}
			}

			logRequest(r, logger, info, status, start)

			return nil
		}
	}
}

func logRequest(r *http.Request, logger *slog.Logger, info *reqinfo.Info, status int, start time.Time) {
	l := logger
	if l == nil {
		l = info.Logger
	}

	attrs := []slog.Attr{
		slog.String("method", r.Method),
		slog.String("path", r.URL.Path),
		slog.Int("status", status),
		slog.Int64("bytes", info.Bytes),
		slog.Duration("duration", time.Since(start)),
	}

	if info.Pattern != "" {
		attrs = append(attrs, slog.String("route", info.Pattern))
	}

	if info.ClientIP.IsValid() {
		attrs = append(attrs, slog.String("ip", info.ClientIP.String()))
	}

	if info.RequestID != "" {
		attrs = append(attrs, slog.String("request_id", info.RequestID))
	}

	if p, ok := info.Principal.(interface{ PrincipalID() string }); ok {
		attrs = append(attrs, slog.String("principal", p.PrincipalID()))
	}

	level := slog.LevelInfo
	switch {
	case status >= 500 && status != sienna.StatusClientClosedRequest:
		level = slog.LevelError
	case status >= 400:
		level = slog.LevelWarn
	}

	l.LogAttrs(r.Context(), level, "http request", attrs...)
}
