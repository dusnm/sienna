// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package middleware

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"

	"github.com/dusnm/sienna"
	"github.com/dusnm/sienna/internal/reqinfo"
)

// RequestIDHeader is the response header carrying the request ID.
const RequestIDHeader = "X-Request-ID"

// RequestID assigns every request an ID, available through
// sienna.RequestID(ctx), echoed in the X-Request-ID response header and
// included in problem responses, access logs and audit events.
//
// When trustedHeader is not empty, a well-formed ID found in that request
// header is used instead of generating one. Only set it when a trusted
// reverse proxy sets the header (e.g. NGINX's $request_id), since clients
// could otherwise inject IDs into your logs.
func RequestID(trustedHeader string) sienna.Middleware {
	return func(next sienna.HandlerFunc) sienna.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) error {
			id := ""
			if trustedHeader != "" {
				if v := r.Header.Get(trustedHeader); validRequestID(v) {
					id = v
				}
			}

			if id == "" {
				id = newRequestID()
			}

			reqinfo.From(r.Context()).RequestID = id
			w.Header().Set(RequestIDHeader, id)

			return next(w, r)
		}
	}
}

func newRequestID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])

	return hex.EncodeToString(b[:])
}

func validRequestID(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}

	for _, c := range []byte(s) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == '-', c == '_', c == '.', c == ':':
		default:
			return false
		}
	}

	return true
}
