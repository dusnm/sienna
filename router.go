// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package sienna

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"reflect"
	"runtime"
	"strings"
	"sync"

	"github.com/dusnm/sienna/internal/reqinfo"
)

type config struct {
	logger          *slog.Logger
	errorHandler    ErrorHandler
	pages           PageRenderer
	errorPage       string
	problemTypeBase string
	apiPrefixes     []string
	routes          []RouteInfo
}

// Option configures a Router.
type Option func(*config)

// WithLogger sets the logger used by the router and exposed to handlers
// through Logger(ctx). Defaults to slog.Default().
func WithLogger(l *slog.Logger) Option {
	return func(c *config) { c.logger = l }
}

// WithErrorHandler replaces the default error handler entirely.
func WithErrorHandler(h ErrorHandler) Option {
	return func(c *config) { c.errorHandler = h }
}

// WithErrorPage makes the default error handler render HTML errors with
// the given page. The page receives a Problem as its data.
func WithErrorPage(pages PageRenderer, page string) Option {
	return func(c *config) {
		c.pages = pages
		c.errorPage = page
	}
}

// WithProblemTypeBase makes problem "type" members absolute URIs formed by
// appending the error code to base, e.g. "https://example.com/problems/"
// yields "https://example.com/problems/validation_error". By default the
// type is "about:blank".
func WithProblemTypeBase(base string) Option {
	return func(c *config) { c.problemTypeBase = base }
}

// Router registers routes on a net/http ServeMux.
//
// Middleware added with Use on the root router runs for every request,
// including ones that match no route. Middleware added on groups, and
// per-route middleware, runs only for the matched route.
type Router struct {
	mux    *http.ServeMux
	cfg    *config
	root   bool
	prefix string
	mw     []Middleware
	api    bool
	routes int

	once    sync.Once
	handler HandlerFunc
}

// New creates a root router.
func New(opts ...Option) *Router {
	cfg := &config{}
	for _, o := range opts {
		o(cfg)
	}

	if cfg.logger == nil {
		cfg.logger = slog.Default()
	}

	if cfg.errorHandler == nil {
		cfg.errorHandler = newDefaultErrorHandler(cfg).Handle
	}

	return &Router{
		mux:  http.NewServeMux(),
		cfg:  cfg,
		root: true,
	}
}

// Use appends middleware. It must be called before routes are registered
// on this router.
func (r *Router) Use(mw ...Middleware) {
	if r.routes > 0 {
		panic("sienna: Use called after routes were registered on this router")
	}

	r.mw = append(r.mw, mw...)
}

// API marks routes registered on this router from now on as API routes:
// their errors are always rendered as application/problem+json.
func (r *Router) API() *Router {
	r.api = true
	if r.prefix != "" && r.prefix != "/" {
		r.cfg.apiPrefixes = append(r.cfg.apiPrefixes, strings.TrimSuffix(r.prefix, "/"))
	}

	return r
}

// isAPIPath reports whether an unmatched path falls under an API group, so
// its 404/405 is rendered as a problem too.
func (c *config) isAPIPath(p string) bool {
	for _, prefix := range c.apiPrefixes {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}

	return false
}

// Group returns a sub-router whose routes are prefixed with prefix and
// wrapped in the given middleware (after any inherited group middleware).
func (r *Router) Group(prefix string, mw ...Middleware) *Router {
	var inherited []Middleware
	if !r.root {
		inherited = r.mw
	}

	return &Router{
		mux:    r.mux,
		cfg:    r.cfg,
		prefix: joinPath(r.prefix, prefix),
		mw:     append(append([]Middleware(nil), inherited...), mw...),
		api:    r.api,
	}
}

// Route creates a group and passes it to fn.
func (r *Router) Route(prefix string, fn func(g *Router)) *Router {
	g := r.Group(prefix)
	fn(g)

	return g
}

// Get registers a GET (and implicitly HEAD) route.
func (r *Router) Get(path string, h HandlerFunc, mw ...Middleware) {
	r.Handle(http.MethodGet, path, h, mw...)
}

// Post registers a POST route.
func (r *Router) Post(path string, h HandlerFunc, mw ...Middleware) {
	r.Handle(http.MethodPost, path, h, mw...)
}

// Put registers a PUT route.
func (r *Router) Put(path string, h HandlerFunc, mw ...Middleware) {
	r.Handle(http.MethodPut, path, h, mw...)
}

// Patch registers a PATCH route.
func (r *Router) Patch(path string, h HandlerFunc, mw ...Middleware) {
	r.Handle(http.MethodPatch, path, h, mw...)
}

// Delete registers a DELETE route.
func (r *Router) Delete(path string, h HandlerFunc, mw ...Middleware) {
	r.Handle(http.MethodDelete, path, h, mw...)
}

// Handle registers h for method and path. An empty method matches all
// methods. Path follows net/http.ServeMux pattern syntax ("/members/{id}",
// "/files/{path...}"), with one convenience: a path of "/" means the exact
// root of the router (or group) rather than a catch-all subtree.
//
// Per-route middleware (mw) runs inside the router's group middleware.
func (r *Router) Handle(method, path string, h HandlerFunc, mw ...Middleware) {
	r.handle(KindRoute, method, path, h, mw...)
}

func (r *Router) handle(kind, method, path string, h HandlerFunc, mw ...Middleware) {
	r.routes++

	chain := h
	if len(r.mw) != 0 && !r.root || len(mw) != 0 {
		var all []Middleware
		if !r.root {
			all = append(all, r.mw...)
		}

		all = append(all, mw...)
		chain = Chain(all...)(h)
	}

	api := r.api
	pattern := r.pattern(method, path)

	var names []string
	if !r.root {
		names = funcNames(r.mw)
	}

	r.record(RouteInfo{
		Method:     method,
		Pattern:    pattern,
		Kind:       kind,
		API:        api,
		Middleware: append(names, funcNames(mw)...),
		Handler:    FuncName(h),
	})

	r.mux.Handle(pattern, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		info := reqinfo.From(req.Context())
		info.Matched = true
		info.Pattern = req.Pattern
		info.API = info.API || api
		info.Err = chain(w, req)
	}))
}

// Mount serves a standard http.Handler under prefix, with the prefix
// stripped from the request path. The handler owns its responses.
func (r *Router) Mount(prefix string, h http.Handler) {
	r.routes++
	full := joinPath(r.prefix, prefix)
	sub := strings.TrimSuffix(full, "/")
	stripped := http.StripPrefix(sub, h)
	r.record(RouteInfo{Pattern: sub + "/", Kind: KindMount, Handler: fmt.Sprintf("%T", h)})

	r.mux.Handle(sub+"/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		info := reqinfo.From(req.Context())
		info.Matched = true
		info.Pattern = req.Pattern
		stripped.ServeHTTP(w, req)
	}))
}

// Static serves files from fsys under prefix. Directory listings are
// disabled; missing files go through the error handler as 404s.
func (r *Router) Static(prefix string, fsys fs.FS) {
	r.routes++
	full := strings.TrimSuffix(joinPath(r.prefix, prefix), "/")
	fileServer := http.StripPrefix(full, http.FileServerFS(noListingFS{fsys}))
	r.record(RouteInfo{Method: http.MethodGet, Pattern: "GET " + full + "/", Kind: KindStatic, Handler: "http.FileServerFS"})

	r.mux.Handle("GET "+full+"/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		// Matched is left false so 404s from the file server are
		// intercepted and rendered by the error handler.
		reqinfo.From(req.Context()).Pattern = req.Pattern
		fileServer.ServeHTTP(w, req)
	}))
}

// HealthCheck is a named readiness check.
type HealthCheck struct {
	Name  string
	Check func(context.Context) error
}

// Health registers a JSON health endpoint. It responds 200 with
// {"data":{"status":"ok"}} or 503 naming the failing checks.
func (r *Router) Health(path string, checks ...HealthCheck) {
	g := r.Group("").API()
	g.handle(KindHealth, http.MethodGet, path, func(w http.ResponseWriter, req *http.Request) error {
		var failed []FieldError
		var causes []error
		for _, c := range checks {
			if err := c.Check(req.Context()); err != nil {
				failed = append(failed, FieldError{Parameter: c.Name, Detail: "check failed"})
				causes = append(causes, err)
			}
		}

		if len(failed) != 0 {
			return &HTTPError{
				Status:  http.StatusServiceUnavailable,
				Code:    "unhealthy",
				Message: "One or more health checks failed.",
				Fields:  failed,
				Err:     errors.Join(causes...),
			}
		}

		return OK(w, map[string]string{"status": "ok"})
	})
}

func (r *Router) pattern(method, p string) string {
	var full string
	switch {
	case p == "/" || p == "":
		if r.prefix == "" || r.prefix == "/" {
			full = "/{$}"
		} else {
			full = r.prefix
		}
	default:
		full = joinPath(r.prefix, p)
	}

	if method == "" {
		return full
	}

	return method + " " + full
}

func joinPath(prefix, p string) string {
	if prefix == "" {
		if p == "" {
			return ""
		}

		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}

		return p
	}

	if p == "" {
		return prefix
	}

	joined := path.Join(prefix, p)
	if strings.HasSuffix(p, "/") && !strings.HasSuffix(joined, "/") {
		joined += "/"
	}

	return joined
}

// ServeHTTP implements http.Handler.
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.once.Do(func() {
		r.handler = Chain(r.mw...)(r.dispatch)
	})

	info := &reqinfo.Info{
		Logger:       r.cfg.logger,
		ErrorHandler: r.cfg.errorHandler,
		Method:       req.Method,
		Path:         req.URL.Path,
		RemoteAddr:   req.RemoteAddr,
	}

	req = req.WithContext(reqinfo.With(req.Context(), info))
	rw := &responseWriter{ResponseWriter: w, info: info}

	if err := r.handler(rw, req); err != nil {
		r.cfg.errorHandler(rw, req, err)
	}
}

// dispatch hands the request to the mux and converts the mux's own 404
// and 405 responses into errors so they are rendered consistently.
func (r *Router) dispatch(w http.ResponseWriter, req *http.Request) error {
	info := reqinfo.From(req.Context())
	iw := &interceptWriter{ResponseWriter: w, info: info}
	r.mux.ServeHTTP(iw, req)

	if iw.intercepted != 0 && r.cfg.isAPIPath(req.URL.Path) {
		info.API = true
	}

	switch iw.intercepted {
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusMethodNotAllowed:
		return ErrMethodNotAllowed
	}

	err := info.Err
	info.Err = nil

	return err
}

// interceptWriter swallows 404 and 405 responses written by the mux itself
// (or by Static's file server) so the error handler can write them instead.
type interceptWriter struct {
	http.ResponseWriter
	info        *reqinfo.Info
	intercepted int
}

func (iw *interceptWriter) WriteHeader(status int) {
	if iw.intercepted != 0 {
		return
	}

	if !iw.info.Matched && !iw.info.Wrote &&
		(status == http.StatusNotFound || status == http.StatusMethodNotAllowed) {
		iw.intercepted = status
		// Drop headers set by http.Error; keep Allow.
		h := iw.Header()
		h.Del("Content-Type")
		h.Del("X-Content-Type-Options")
		h.Del("Content-Length")

		return
	}

	iw.ResponseWriter.WriteHeader(status)
}

func (iw *interceptWriter) Write(p []byte) (int, error) {
	if iw.intercepted != 0 {
		return len(p), nil
	}

	return iw.ResponseWriter.Write(p)
}

func (iw *interceptWriter) Unwrap() http.ResponseWriter {
	return iw.ResponseWriter
}

func (iw *interceptWriter) Flush() {
	if iw.intercepted != 0 {
		return
	}

	_ = http.NewResponseController(iw.ResponseWriter).Flush()
}

// noListingFS hides directories that have no index.html, which turns
// directory listings into 404s.
type noListingFS struct {
	fs.FS
}

func (n noListingFS) Open(name string) (fs.File, error) {
	f, err := n.FS.Open(name)
	if err != nil {
		return nil, err
	}

	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}

	if st.IsDir() {
		index, err := n.FS.Open(path.Join(name, "index.html"))
		if err != nil {
			_ = f.Close()
			return nil, fs.ErrNotExist
		}

		_ = index.Close()
	}

	return f, nil
}

// Route kinds reported by Routes.
const (
	KindRoute  = "route"
	KindStatic = "static"
	KindMount  = "mount"
	KindHealth = "health"
)

// RouteInfo describes a registered route.
type RouteInfo struct {
	// Method is empty for routes matching every method.
	Method string `json:"method"`
	// Pattern is the full net/http.ServeMux pattern, e.g. "GET /members/{id}".
	Pattern string `json:"pattern"`
	Kind    string `json:"kind"`
	API     bool   `json:"api"`
	// Middleware lists group and per-route middleware, outermost first.
	// Global middleware is reported by Router.Middleware.
	Middleware []string `json:"middleware"`
	Handler    string   `json:"handler"`
}

func (r *Router) record(ri RouteInfo) {
	if ri.Middleware == nil {
		ri.Middleware = []string{}
	}

	r.cfg.routes = append(r.cfg.routes, ri)
}

// Routes returns every route registered on the router and its groups, in
// registration order.
func (r *Router) Routes() []RouteInfo {
	return append([]RouteInfo(nil), r.cfg.routes...)
}

// Middleware returns the names of the middleware added with Use on this
// router. On the root router this is the global middleware stack.
func (r *Router) Middleware() []string {
	return funcNames(r.mw)
}

func funcNames(mw []Middleware) []string {
	names := make([]string, 0, len(mw))
	for _, m := range mw {
		names = append(names, FuncName(m))
	}

	return names
}

// FuncName returns a short, readable name for a function value:
// "github.com/dusnm/sienna/auth.Require.func1" becomes "auth.Require" and
// the method value "main.(*app).index-fm" becomes "main.(*app).index".
func FuncName(f any) string {
	v := reflect.ValueOf(f)
	if v.Kind() != reflect.Func || v.IsNil() {
		return fmt.Sprintf("%T", f)
	}

	fn := runtime.FuncForPC(v.Pointer())
	if fn == nil {
		return "unknown"
	}

	name := fn.Name()
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}

	name = strings.TrimSuffix(name, "-fm")
	for {
		i := strings.LastIndex(name, ".")
		if i < 0 {
			break
		}

		last := name[i+1:]
		if !isClosureSuffix(last) {
			break
		}

		name = name[:i]
	}

	return name
}

// isClosureSuffix matches the "func1" / "1" / "gowrap1" segments the
// compiler appends to closures.
func isClosureSuffix(s string) bool {
	s = strings.TrimPrefix(s, "func")
	s = strings.TrimPrefix(s, "gowrap")
	if s == "" {
		return false
	}

	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}

	return true
}
