# sienna

A small, dependency-free HTTP framework on top of `net/http`, extracted
from [polyring](https://codeberg.org/dusnm/polyring).

- Handlers return errors: `func(w http.ResponseWriter, r *http.Request) error`
- One error path: errors become RFC 9457 problem details (JSON) or an HTML
  error page, with the right status code
- A consistent JSON success envelope, with RFC 8288 pagination links
- Groups and per-route middleware on top of the standard `ServeMux` patterns
- Pluggable per-route authentication, audit logging, real-IP resolution,
  access logging, CSRF protection, secure headers
- TCP or unix socket serving with timeouts and graceful shutdown, over HTTP or TLS

Rate limiting and IP banning are intentionally left to the reverse proxy.

```
go get github.com/dusnm/sienna
```

Requires Go 1.26.

## The `sienna` command

```
go install github.com/dusnm/sienna/cmd/sienna@latest
```

| Command | What it does |
|---|---|
| `sienna init [--kind web\|api\|full] <module> [dir]` | Scaffolds a project: config from env, service container, middleware stack, session-cookie and/or bearer-token auth, sample handlers with tests, templates, `.env` with fresh secrets. Runs `go mod tidy` and `git init`. |
| `sienna new handler <pkg>/<func> [--api] [--method POST] [--path /x]` | Generates a handler and test, and adds the route and import to `pkg/app/routes.go`. |
| `sienna new page <name>` | Generates a template, handler and test, and registers a `GET /<name>` route. |
| `sienna new middleware <name>` / `sienna new authenticator <name>` | Generates `pkg/mw/<name>.go` or `pkg/identity/<name>.go` with a test, and prints the wiring snippet. |
| `sienna dev [--addr host:port]` | Builds and runs the app with `.env` and `APP_DEV=1`, and rebuilds and restarts when Go files, `go.mod` or `.env` change. If a build fails, the last good version keeps running. Templates and assets are served from disk, so edits to them need no restart. |
| `sienna routes [--json]` | Lists every route with its kind, API flag, middleware and handler. |
| `sienna build [--target linux/amd64,linux/arm64] [--deploy]` | Builds static, trimmed binaries with the version stamped in. With `--deploy`, it also writes a hardened systemd unit (unix socket, `DynamicUser`), an NGINX config (where rate limiting lives) and install notes to `dist/deploy/`. |

Until sienna is published, scaffold against a local checkout with
`sienna init --replace /path/to/sienna example.com/myapp`.

Generated projects use the polyring layout:

```
main.go  cmd/  pkg/{config,container,app,identity,handlers/<feature>,mw}  templates/  assets/
```

`// sienna:routes` and `// sienna:api-routes` in `pkg/app/routes.go` mark
where `sienna new` inserts routes. Without them, `new` prints the line for
you to place yourself.

## Quick start

```go
r := sienna.New(
	sienna.WithLogger(logger),
	sienna.WithErrorPage(pages, "error.html"), // optional, for HTML errors
)

r.Use(
	middleware.Recover(),
	middleware.RequestID(""),
	audit.Middleware(audit.NewSlogSink(auditLogger)),
	middleware.RealIP(middleware.MustParsePrefixes("127.0.0.1")...),
	middleware.AccessLog(nil),
	middleware.SecureHeaders(middleware.SecureHeadersConfig{}),
	csrf, // middleware.CSRF()
	auth.Identify(sessions, apiKeys),
)

r.Static("/assets/", assets)
r.Health("/healthz")

r.Get("/", index)
r.Get("/login", loginPage, auth.Guest("/manage"))
r.Post("/login", login, audit.Action("auth.login"), auth.Guest("/manage"))

r.Route("/manage", func(m *sienna.Router) {
	m.Use(auth.Require(auth.RedirectTo("/login"), auth.Roles("admin")))
	m.Get("/", manage)                 // matches exactly /manage
})

r.Route("/api", func(api *sienna.Router) {
	api.API()                          // errors are always problem+json
	api.Get("/members", list)
	api.Get("/members/{id}", show)
	api.Post("/members", create, audit.Action("member.create"), auth.Require(auth.Roles("admin")))
})

srv := server.New(server.Config{Network: server.Unix, SocketPath: "/run/app/app.sock"}, r)
srv.OnShutdown(db)
ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
defer stop()
err := srv.Run(ctx)
```

Set `TLSCertFile` and `TLSKeyFile` in `server.Config` to serve HTTPS (HTTP/2
and HTTP/1.1) yourself, e.g. in development with a
[mkcert](https://github.com/FiloSottile/mkcert) certificate; leave them empty
behind a reverse proxy that terminates TLS.

See [`examples/basic`](examples/basic/main.go) for a complete, runnable app:

```
go run ./examples/basic
```

## Routing

- Paths use `net/http.ServeMux` syntax: `/members/{id}`, `/files/{path...}`.
- `"/"` means the exact root of the router or group, never a catch-all.
  Other paths ending in `/` keep `ServeMux`'s subtree meaning.
- Root `Use` middleware runs for **every** request, including 404s. Group
  `Use` and per-route middleware run only for matched routes.
- Middleware runs in declaration order: first listed = outermost.
- Requests that match no route, or match with the wrong method, go through
  the error handler as 404/405 (with `Allow`), like any other error.
- `sienna.Adapt` wraps standard `func(http.Handler) http.Handler` middleware.

## Errors

```go
return sienna.NotFound("Member not found.")
return sienna.Conflict("A member with this link already exists.").WithCode("member_exists")
return sienna.Internal(err) // the client sees a generic message; err is logged
```

Any error works: plain errors are 500s, `*http.MaxBytesError` is 413,
`*sienna.ValidationError` is 422, and a cancelled client context is
logged as 499 with no response written.

Errors are negotiated by `Accept`: API groups always get
`application/problem+json`. Otherwise, HTML error pages are used when
configured, and plain text is the fallback.

```json
{
  "type": "about:blank",
  "title": "Unprocessable Entity",
  "status": 422,
  "detail": "The request failed validation.",
  "instance": "/api/members",
  "code": "validation_error",
  "request_id": "5b5a7fc07acbc3d99645b8ec1994d402",
  "errors": [{ "pointer": "/link", "detail": "must be an https URL" }]
}
```

`errors[].pointer` is an RFC 6901 JSON Pointer into the request body.
Query and form fields use `parameter` instead. Set
`sienna.WithProblemTypeBase("https://example.com/problems/")` to turn codes
into `type` URIs.

## JSON responses

| Helper | Status | Body |
|---|---|---|
| `sienna.OK(w, v)` | 200 | `{"data": v}` |
| `sienna.Created(w, location, v)` | 201 + `Location` | `{"data": v}` |
| `sienna.Accepted(w, v)` | 202 | `{"data": v}` |
| `sienna.NoContent(w)` | 204 | none |
| `sienna.Paginated(w, r, items, page)` | 200 + `Link` | `{"data": [...], "meta": {"total", "limit", "offset"}}` |
| `sienna.JSON(w, status, v)` | any | `v` as-is (escape hatch) |

Set `page.Extra` to add fields to `meta`, such as sums over the whole
collection. It must encode as a JSON object and can't set `total`, `limit`
or `offset`:

```go
page.Extra = struct {
	Sum int64 `json:"sum"`
}{sum}
// "meta": {"total": 45, "limit": 10, "offset": 20, "sum": 1234}
```

Lists that aren't paginated are just `{"data": [...]}`. Nil slices encode
as `[]`. Bodies are fully encoded before the status is written, so an
encoding failure becomes a clean 500.

Request decoding:

```go
in, err := sienna.DecodeJSON[NewMember](r, 16<<10) // 400/413/415/422
form, err := sienna.DecodeForm(r, 4<<10)
page, err := sienna.ParsePage(r, 20, 100)          // ?limit=&offset=
```

If the payload implements `Validate() error`, it is validated. Return a
`*sienna.ValidationError` (`v.Add("/link", "must be an https URL")`) to get
per-field problems.

## HTML

```go
pages, err := render.New(templatesFS, render.Options{}) // templates/*.html + layouts/ + partials/
return pages.Render(w, http.StatusOK, "index.html", data)
r.Get("/about", pages.Page("about.html", http.StatusOK, nil))
```

All templates are parsed once at startup, and parse errors are returned
rather than panicking. Every page gets its own copy of the shared layouts,
so pages can override `{{block}}`s independently. Pages render into a
buffer, so a template error produces a proper 500, never a half-written
page. Set `Reload: true` during development.

## Authentication

Implement `auth.Authenticator` for each credential type. Return
`auth.ErrNoCredentials` when the request doesn't carry yours:

```go
func (s Sessions) Authenticate(r *http.Request) (auth.Principal, error)
```

- `auth.Identify(a...)` (global) resolves the principal and never rejects.
- `auth.Require(opts...)` (per route or group) returns 401, or redirects
  with `auth.RedirectTo(url)`. `auth.Roles(...)` and `auth.Allow(fn)` return
  403 when they fail.
- `auth.Guest(url)` redirects signed-in users away (login pages).
- `auth.From[T](ctx)` gives typed access to the principal, and
  `auth.SetPrincipal(ctx, p)` updates it after a login.
- Authenticators implementing `Challenge() string` add `WWW-Authenticate`
  to 401s.

## Audit logging

Audit events record security-relevant actions, separately from access
logs, and never include bodies, cookies or credentials.

- Recorded automatically: authentication denials and invalid credentials,
  untrusted proxies, rejected cross-origin requests, and every 5xx
  (including panics).
- `audit.Action("member.delete")` records an event for every request to a
  route. The outcome comes from the status: success, denied (401/403) or
  failure.
- `audit.Add(ctx, attrs...)` enriches that event, and
  `audit.Record(ctx, ...)` writes ad-hoc events.

## License

Copyright (C) 2026 Dušan Mitrović

sienna is free software: you can redistribute it and/or modify it under the
terms of the GNU Lesser General Public License, version 3 only
(LGPL-3.0-only), as published by the Free Software Foundation. See
[LICENSE](LICENSE), which contains the LGPLv3 followed by the GPLv3 it builds on.
