// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package middleware

import (
	"net/http"

	"github.com/dusnm/sienna"
)

// BodyLimit caps request bodies at n bytes. Reading past the limit fails
// with *http.MaxBytesError, which the error handler maps to 413.
func BodyLimit(n int64) sienna.Middleware {
	return func(next sienna.HandlerFunc) sienna.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) error {
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, n)
			}

			return next(w, r)
		}
	}
}
