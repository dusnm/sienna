// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

// Command basic demonstrates sienna: HTML pages with cookie sign-in, a
// JSON API with bearer tokens, per-route authentication, audit logging and
// graceful shutdown on TCP or a unix socket.
//
//	go run ./examples/basic -addr localhost:8080
//	go run ./examples/basic -network unix -socket /tmp/sienna/app.sock -trusted 127.0.0.1
//
// A random admin token is generated at startup and logged. Use it as the
// sign-in token for user "admin" and as the API bearer token.
package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"errors"
	"flag"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/dusnm/sienna"
	"github.com/dusnm/sienna/audit"
	"github.com/dusnm/sienna/auth"
	"github.com/dusnm/sienna/middleware"
	"github.com/dusnm/sienna/render"
	"github.com/dusnm/sienna/server"
)

var (
	//go:embed templates
	templates embed.FS
	//go:embed assets
	assets embed.FS
)

// ---- domain ----------------------------------------------------------

type Member struct {
	ID     int    `json:"id"`
	Author string `json:"author"`
	Link   string `json:"link"`
}

// NewMember is the API payload for creating a member.
type NewMember struct {
	Author string `json:"author"`
	Link   string `json:"link"`
}

// Validate implements sienna.Validator.
func (m NewMember) Validate() error {
	var v sienna.ValidationError
	if strings.TrimSpace(m.Author) == "" {
		v.Add("/author", "is required")
	}

	if u, err := url.Parse(m.Link); err != nil || u.Scheme != "https" || u.Host == "" {
		v.Add("/link", "must be an https URL")
	}

	return v.Err()
}

type store struct {
	mu      sync.Mutex
	nextID  int
	members []Member
}

func (s *store) all() []Member {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.members)
}

func (s *store) get(id int) (Member, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, m := range s.members {
		if m.ID == id {
			return m, true
		}
	}

	return Member{}, false
}

func (s *store) add(n NewMember) (Member, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, m := range s.members {
		if m.Link == n.Link {
			return Member{}, errMemberExists
		}
	}

	s.nextID++
	m := Member{ID: s.nextID, Author: n.Author, Link: n.Link}
	s.members = append(s.members, m)

	return m, nil
}

func (s *store) remove(id int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	before := len(s.members)
	s.members = slices.DeleteFunc(s.members, func(m Member) bool { return m.ID == id })

	return len(s.members) != before
}

var errMemberExists = errors.New("member already exists")

// ---- authentication --------------------------------------------------

type user struct {
	name  string
	admin bool
}

func (u user) PrincipalID() string { return u.name }

func (u user) HasRole(role string) bool { return role == "admin" && u.admin }

// sessions authenticates a signed "session" cookie.
type sessions struct{ key []byte }

const sessionCookie = "session"

func (s sessions) sign(name string) string {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte(name))

	return name + "." + hex.EncodeToString(mac.Sum(nil))
}

func (s sessions) Authenticate(r *http.Request) (auth.Principal, error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil, auth.ErrNoCredentials
	}

	name, _, ok := strings.Cut(c.Value, ".")
	if !ok || !hmac.Equal([]byte(c.Value), []byte(s.sign(name))) {
		return nil, errors.New("invalid session signature")
	}

	return user{name: name, admin: name == "admin"}, nil
}

// bearer authenticates "Authorization: Bearer <token>".
type bearer struct{ token string }

func (b bearer) Authenticate(r *http.Request) (auth.Principal, error) {
	h := r.Header.Get("Authorization")
	tok, ok := strings.CutPrefix(h, "Bearer ")
	if !ok {
		return nil, auth.ErrNoCredentials
	}

	if subtle.ConstantTimeCompare([]byte(tok), []byte(b.token)) != 1 {
		return nil, errors.New("invalid bearer token")
	}

	return user{name: "admin", admin: true}, nil
}

func (bearer) Challenge() string { return `Bearer realm="api"` }

// ---- handlers --------------------------------------------------------

type app struct {
	store    *store
	pages    *render.Renderer
	sessions sessions
	token    string
}

func (a *app) index(w http.ResponseWriter, r *http.Request) error {
	data := map[string]any{"Members": a.store.all()}
	if u, ok := auth.From[user](r.Context()); ok {
		data["User"] = u.name
	}

	return a.pages.Render(w, http.StatusOK, "index.html", data)
}

func (a *app) login(w http.ResponseWriter, r *http.Request) error {
	form, err := sienna.DecodeForm(r, 4<<10)
	if err != nil {
		return err
	}

	name := form.Get("username")
	audit.Add(r.Context(), slog.String("username", name))

	if name != "admin" || subtle.ConstantTimeCompare([]byte(form.Get("token")), []byte(a.token)) != 1 {
		return a.pages.Render(w, http.StatusUnauthorized, "login.html", map[string]any{
			"Error": "Invalid credentials.",
		})
	}

	auth.SetPrincipal(r.Context(), user{name: name, admin: true})
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    a.sessions.sign(name),
		Path:     "/",
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteStrictMode,
	})

	return sienna.Redirect(w, r, "/manage", http.StatusSeeOther)
}

func (a *app) logout(w http.ResponseWriter, r *http.Request) error {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1})

	return sienna.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *app) manage(w http.ResponseWriter, r *http.Request) error {
	u, _ := auth.From[user](r.Context())

	return a.pages.Render(w, http.StatusOK, "manage.html", map[string]any{
		"User":    u.name,
		"Members": a.store.all(),
	})
}

func (a *app) apiList(w http.ResponseWriter, r *http.Request) error {
	return sienna.OK(w, a.store.all())
}

func (a *app) apiListPaged(w http.ResponseWriter, r *http.Request) error {
	page, err := sienna.ParsePage(r, 2, 100)
	if err != nil {
		return err
	}

	all := a.store.all()
	page.Total = len(all)
	lo := min(page.Offset, len(all))
	hi := min(lo+page.Limit, len(all))

	return sienna.Paginated(w, r, all[lo:hi], page)
}

func memberID(r *http.Request) (int, error) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id < 1 {
		return 0, sienna.BadRequest("Invalid member ID.").
			WithFields(sienna.FieldError{Parameter: "id", Detail: "must be a positive integer"})
	}

	return id, nil
}

func (a *app) apiGet(w http.ResponseWriter, r *http.Request) error {
	id, err := memberID(r)
	if err != nil {
		return err
	}

	m, ok := a.store.get(id)
	if !ok {
		return sienna.NotFound("Member not found.")
	}

	return sienna.OK(w, m)
}

func (a *app) apiCreate(w http.ResponseWriter, r *http.Request) error {
	in, err := sienna.DecodeJSON[NewMember](r, 16<<10)
	if err != nil {
		return err
	}

	m, err := a.store.add(in)
	if errors.Is(err, errMemberExists) {
		return sienna.Conflict("A member with this link already exists.").WithCode("member_exists")
	}

	if err != nil {
		return sienna.Internal(err)
	}

	audit.Add(r.Context(), slog.Int("member_id", m.ID))

	return sienna.Created(w, "/api/members/"+strconv.Itoa(m.ID), m)
}

func (a *app) apiDelete(w http.ResponseWriter, r *http.Request) error {
	id, err := memberID(r)
	if err != nil {
		return err
	}

	audit.Add(r.Context(), slog.Int("member_id", id))
	if !a.store.remove(id) {
		return sienna.NotFound("Member not found.")
	}

	return sienna.NoContent(w)
}

func (a *app) boom(http.ResponseWriter, *http.Request) error {
	panic("something went terribly wrong")
}

// ---- wiring ----------------------------------------------------------

func main() {
	network := flag.String("network", "tcp", "tcp, tcp4, tcp6 or unix")
	addr := flag.String("addr", "localhost:8080", "listen address for tcp networks")
	socket := flag.String("socket", "/tmp/sienna/app.sock", "socket path for the unix network")
	trusted := flag.String("trusted", "", "comma separated trusted proxy addresses or CIDRs")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	auditLogger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	if err := run(logger, auditLogger, *network, *addr, *socket, *trusted); err != nil {
		logger.Error("fatal", slog.Any("error", err))
		os.Exit(1)
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)

	return hex.EncodeToString(b)
}

func run(logger, auditLogger *slog.Logger, network, addr, socket, trusted string) error {
	nw, err := server.ParseNetwork(network)
	if err != nil {
		return err
	}

	var proxies []string
	if trusted != "" {
		proxies = strings.Split(trusted, ",")
	}

	prefixes, err := middleware.ParsePrefixes(proxies...)
	if err != nil {
		return err
	}

	pages, err := render.New(templates, render.Options{})
	if err != nil {
		return err
	}

	assetsFS, err := fs.Sub(assets, "assets")
	if err != nil {
		return err
	}

	csrf, err := middleware.CSRF()
	if err != nil {
		return err
	}

	a := &app{
		store:    &store{},
		pages:    pages,
		sessions: sessions{key: []byte(randomHex(32))},
		token:    randomHex(16),
	}

	logger.Info("demo credentials", slog.String("username", "admin"), slog.String("token", a.token))

	r := newRouter(a, logger, auditLogger, prefixes, csrf, assetsFS)

	srv := server.New(server.Config{
		Network:    nw,
		Addr:       addr,
		SocketPath: socket,
		Logger:     logger,
	}, r)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return srv.Run(ctx)
}

func newRouter(
	a *app,
	logger, auditLogger *slog.Logger,
	proxies []netip.Prefix,
	csrf sienna.Middleware,
	assetsFS fs.FS,
) *sienna.Router {
	r := sienna.New(
		sienna.WithLogger(logger),
		sienna.WithErrorPage(a.pages, "error.html"),
	)

	r.Use(
		middleware.Recover(),
		middleware.RequestID(""),
		audit.Middleware(audit.NewSlogSink(auditLogger)),
		middleware.RealIP(proxies...),
		middleware.AccessLog(nil),
		middleware.SecureHeaders(middleware.SecureHeadersConfig{
			ContentSecurityPolicy: "default-src 'self'; frame-ancestors 'none'",
		}),
		csrf,
		auth.Identify(a.sessions, bearer{token: a.token}),
	)

	r.Static("/assets/", assetsFS)
	r.Health("/healthz")

	// HTML pages.
	r.Get("/", a.index)
	r.Get("/login", a.pages.Page("login.html", http.StatusOK, nil), auth.Guest("/manage"))
	r.Post("/login", a.login, auth.Guest("/manage"), audit.Action("auth.login"))
	r.Post("/logout", a.logout, auth.Require(auth.RedirectTo("/login")))
	r.Get("/boom", a.boom)

	r.Route("/manage", func(m *sienna.Router) {
		m.Use(auth.Require(auth.RedirectTo("/login"), auth.Roles("admin")))
		m.Get("/", a.manage)
	})

	// JSON API.
	r.Route("/api", func(api *sienna.Router) {
		api.API()
		api.Get("/members", a.apiList)
		api.Get("/members/paged", a.apiListPaged)
		api.Get("/members/{id}", a.apiGet)

		api.Route("", func(admin *sienna.Router) {
			admin.Use(auth.Require(auth.Roles("admin")))
			admin.Post("/members", a.apiCreate, middleware.BodyLimit(16<<10), audit.Action("member.create"))
			admin.Delete("/members/{id}", a.apiDelete, audit.Action("member.delete"))
		})
	})

	return r
}
