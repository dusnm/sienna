// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package middleware

import (
	"net/http"

	"github.com/dusnm/sienna"
	"github.com/dusnm/sienna/audit"
)

// CSRF rejects cross-origin, state-changing requests using the standard
// library's http.CrossOriginProtection (Sec-Fetch-Site / Origin based, no
// tokens needed). trustedOrigins (e.g. "https://admin.example.com") are
// allowed to make cross-origin requests.
func CSRF(trustedOrigins ...string) (sienna.Middleware, error) {
	cop := http.NewCrossOriginProtection()
	for _, o := range trustedOrigins {
		if err := cop.AddTrustedOrigin(o); err != nil {
			return nil, err
		}
	}

	return func(next sienna.HandlerFunc) sienna.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) error {
			if err := cop.Check(r); err != nil {
				audit.Record(r.Context(), "csrf.rejected", audit.Denied, err.Error())

				return sienna.Wrap(err, http.StatusForbidden, "Cross-origin request rejected.").
					WithCode("cross_origin_rejected")
			}

			return next(w, r)
		}
	}, nil
}
