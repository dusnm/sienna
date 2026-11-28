// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

// Package middleware provides general purpose sienna middleware.
//
// A typical global stack, outermost first:
//
//	r.Use(
//		middleware.Recover(),
//		middleware.RequestID(""),
//		audit.Middleware(sink),
//		middleware.RealIP(proxies),
//		middleware.AccessLog(nil),
//		middleware.SecureHeaders(middleware.SecureHeadersConfig{}),
//		auth.Identify(sessions),
//	)
package middleware
