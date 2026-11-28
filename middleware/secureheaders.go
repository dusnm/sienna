// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package middleware

import (
	"net/http"
	"strconv"

	"github.com/dusnm/sienna"
)

// SecureHeadersConfig configures SecureHeaders. The zero value sets safe
// defaults that don't interfere with typical pages.
type SecureHeadersConfig struct {
	// ContentSecurityPolicy is sent as Content-Security-Policy when set.
	ContentSecurityPolicy string
	// HSTSMaxAge enables Strict-Transport-Security when positive. Only
	// enable it when the site is served exclusively over HTTPS.
	HSTSMaxAge int
	// HSTSIncludeSubdomains adds includeSubDomains to HSTS.
	HSTSIncludeSubdomains bool
	// FrameOptions defaults to DENY. Set to "-" to omit the header.
	FrameOptions string
	// ReferrerPolicy defaults to strict-origin-when-cross-origin.
	ReferrerPolicy string
}

// SecureHeaders sets common security response headers.
func SecureHeaders(cfg SecureHeadersConfig) sienna.Middleware {
	if cfg.FrameOptions == "" {
		cfg.FrameOptions = "DENY"
	}

	if cfg.ReferrerPolicy == "" {
		cfg.ReferrerPolicy = "strict-origin-when-cross-origin"
	}

	hsts := ""
	if cfg.HSTSMaxAge > 0 {
		hsts = "max-age=" + strconv.Itoa(cfg.HSTSMaxAge)
		if cfg.HSTSIncludeSubdomains {
			hsts += "; includeSubDomains"
		}
	}

	return func(next sienna.HandlerFunc) sienna.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) error {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("Referrer-Policy", cfg.ReferrerPolicy)
			h.Set("Cross-Origin-Opener-Policy", "same-origin")
			if cfg.FrameOptions != "-" {
				h.Set("X-Frame-Options", cfg.FrameOptions)
			}

			if cfg.ContentSecurityPolicy != "" {
				h.Set("Content-Security-Policy", cfg.ContentSecurityPolicy)
			}

			if hsts != "" {
				h.Set("Strict-Transport-Security", hsts)
			}

			return next(w, r)
		}
	}
}
