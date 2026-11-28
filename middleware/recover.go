// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package middleware

import (
	"fmt"
	"net/http"
	"runtime/debug"

	"github.com/dusnm/sienna"
)

// Recover converts panics into 500 errors. The panic value and stack trace
// are logged by the error handler; the client sees a generic message.
// http.ErrAbortHandler is re-panicked so net/http can abort the connection.
func Recover() sienna.Middleware {
	return func(next sienna.HandlerFunc) sienna.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) (err error) {
			defer func() {
				v := recover()
				if v == nil {
					return
				}

				if v == http.ErrAbortHandler {
					panic(v)
				}

				err = sienna.Internal(fmt.Errorf("panic: %v\n%s", v, debug.Stack()))
			}()

			return next(w, r)
		}
	}
}
