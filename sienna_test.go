// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package sienna_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/dusnm/sienna"
)

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func do(t *testing.T, h http.Handler, method, target string, body io.Reader, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, body)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("invalid JSON %q: %v", rec.Body.String(), err)
	}

	return m
}

func TestRootIsExact(t *testing.T) {
	r := sienna.New(sienna.WithLogger(quietLogger()))
	r.Get("/", func(w http.ResponseWriter, _ *http.Request) error {
		return sienna.Text(w, http.StatusOK, "root")
	})

	if rec := do(t, r, "GET", "/", nil); rec.Code != 200 || rec.Body.String() != "root" {
		t.Fatalf("GET / = %d %q", rec.Code, rec.Body.String())
	}

	if rec := do(t, r, "GET", "/other", nil); rec.Code != 404 {
		t.Fatalf("GET /other = %d, want 404", rec.Code)
	}
}

func TestGroupRootAndMiddlewareOrder(t *testing.T) {
	var order []string
	mark := func(name string) sienna.Middleware {
		return func(next sienna.HandlerFunc) sienna.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) error {
				order = append(order, name)
				return next(w, r)
			}
		}
	}

	r := sienna.New(sienna.WithLogger(quietLogger()))
	r.Use(mark("global1"), mark("global2"))
	r.Route("/manage", func(g *sienna.Router) {
		g.Use(mark("group"))
		g.Get("/", func(w http.ResponseWriter, _ *http.Request) error {
			order = append(order, "handler")
			return sienna.NoContent(w)
		}, mark("route"))
	})

	rec := do(t, r, "GET", "/manage", nil)
	if rec.Code != 204 {
		t.Fatalf("status %d", rec.Code)
	}

	want := "global1,global2,group,route,handler"
	if got := strings.Join(order, ","); got != want {
		t.Fatalf("order %s, want %s", got, want)
	}

	// Global middleware also runs for unmatched requests.
	order = nil
	do(t, r, "GET", "/missing", nil)
	if got := strings.Join(order, ","); got != "global1,global2" {
		t.Fatalf("unmatched order %s", got)
	}
}

func TestNotFoundAndMethodNotAllowedAreProblems(t *testing.T) {
	r := sienna.New(sienna.WithLogger(quietLogger()))
	r.Route("/api", func(api *sienna.Router) {
		api.API()
		api.Get("/things/{id}", func(w http.ResponseWriter, _ *http.Request) error { return sienna.OK(w, nil) })
	})

	rec := do(t, r, "PUT", "/api/things/1", nil)
	if rec.Code != 405 {
		t.Fatalf("status %d", rec.Code)
	}

	if ct := rec.Header().Get("Content-Type"); ct != sienna.ProblemContentType {
		t.Fatalf("content type %q", ct)
	}

	if allow := rec.Header().Get("Allow"); !strings.Contains(allow, "GET") {
		t.Fatalf("Allow %q", allow)
	}

	m := decode(t, rec)
	if m["status"].(float64) != 405 || m["title"] != "Method Not Allowed" || m["type"] != "about:blank" {
		t.Fatalf("problem %v", m)
	}

	rec = do(t, r, "GET", "/api/nothing", nil)
	if rec.Code != 404 || rec.Header().Get("Content-Type") != sienna.ProblemContentType {
		t.Fatalf("api 404: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}

	rec = do(t, r, "GET", "/nothing", nil)
	if rec.Code != 404 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("plain 404: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestProblemFromHTTPError(t *testing.T) {
	r := sienna.New(sienna.WithLogger(quietLogger()), sienna.WithProblemTypeBase("https://example.com/problems/"))
	r.API().Get("/c", func(http.ResponseWriter, *http.Request) error {
		return sienna.Conflict("Already exists.").WithCode("member_exists").WithHeader("X-Extra", "1")
	})

	rec := do(t, r, "GET", "/c", nil)
	m := decode(t, rec)
	want := map[string]any{
		"type":     "https://example.com/problems/member_exists",
		"title":    "Conflict",
		"status":   float64(409),
		"detail":   "Already exists.",
		"instance": "/c",
		"code":     "member_exists",
	}

	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %v, want %v", k, m[k], v)
		}
	}

	if rec.Header().Get("X-Extra") != "1" {
		t.Error("extra header missing")
	}
}

func TestInternalErrorsDoNotLeak(t *testing.T) {
	r := sienna.New(sienna.WithLogger(quietLogger()))
	r.API().Get("/x", func(http.ResponseWriter, *http.Request) error {
		return errors.New("db password is hunter2")
	})

	rec := do(t, r, "GET", "/x", nil)
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "hunter2") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}

	// Messages on 5xx HTTPErrors are not shown either.
	r2 := sienna.New(sienna.WithLogger(quietLogger()))
	r2.API().Get("/x", func(http.ResponseWriter, *http.Request) error {
		return sienna.Wrap(errors.New("cause"), 500, "secret detail")
	})

	if rec := do(t, r2, "GET", "/x", nil); strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("leaked: %s", rec.Body.String())
	}
}

func TestErrorAfterWriteDoesNotRewrite(t *testing.T) {
	r := sienna.New(sienna.WithLogger(quietLogger()))
	r.Get("/x", func(w http.ResponseWriter, _ *http.Request) error {
		_ = sienna.Text(w, http.StatusOK, "partial")
		return errors.New("late failure")
	})

	rec := do(t, r, "GET", "/x", nil)
	if rec.Code != 200 || rec.Body.String() != "partial" {
		t.Fatalf("%d %q", rec.Code, rec.Body.String())
	}
}

type payload struct {
	Name  string `json:"name"`
	Inner struct {
		Count int `json:"count"`
	} `json:"inner"`
}

func (p *payload) Validate() error {
	var v sienna.ValidationError
	if p.Name == "" {
		v.Add("/name", "is required")
	}

	return v.Err()
}

func TestDecodeJSON(t *testing.T) {
	r := sienna.New(sienna.WithLogger(quietLogger()))
	r.API().Post("/p", func(w http.ResponseWriter, req *http.Request) error {
		p, err := sienna.DecodeJSON[payload](req, 64)
		if err != nil {
			return err
		}

		return sienna.Created(w, "/p/1", p)
	})

	cases := []struct {
		name, ct, body string
		status         int
		pointer        string
	}{
		{"ok", "application/json", `{"name":"x"}`, 201, ""},
		{"wrong type", "application/json", `{"name":"x","inner":{"count":"no"}}`, 400, "/inner/count"},
		{"unknown field", "application/json", `{"nam":"x"}`, 400, "/nam"},
		{"syntax", "application/json", `{"name":`, 400, ""},
		{"empty", "application/json", ``, 400, ""},
		{"trailing", "application/json", `{"name":"x"} {}`, 400, ""},
		{"too large", "application/json", `{"name":"` + strings.Repeat("a", 100) + `"}`, 413, ""},
		{"media type", "text/plain", `{"name":"x"}`, 415, ""},
		{"validation", "application/merge-patch+json", `{"name":""}`, 422, "/name"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := do(t, r, "POST", "/p", strings.NewReader(c.body), "Content-Type", c.ct)
			if rec.Code != c.status {
				t.Fatalf("status %d, want %d: %s", rec.Code, c.status, rec.Body.String())
			}

			m := decode(t, rec)
			if c.status == 201 {
				if rec.Header().Get("Location") != "/p/1" || m["data"].(map[string]any)["name"] != "x" {
					t.Fatalf("created %v", m)
				}

				return
			}

			if c.pointer != "" {
				errs, _ := m["errors"].([]any)
				if len(errs) != 1 || errs[0].(map[string]any)["pointer"] != c.pointer {
					t.Fatalf("errors %v, want pointer %s", m["errors"], c.pointer)
				}
			}
		})
	}
}

func TestEnvelopes(t *testing.T) {
	r := sienna.New(sienna.WithLogger(quietLogger()))
	r.Get("/nil", func(w http.ResponseWriter, _ *http.Request) error {
		var items []string
		return sienna.OK(w, items)
	})
	r.Get("/paged", func(w http.ResponseWriter, req *http.Request) error {
		p, err := sienna.ParsePage(req, 10, 50)
		if err != nil {
			return err
		}

		p.Total = 45

		return sienna.Paginated(w, req, []int{1}, p)
	})

	if rec := do(t, r, "GET", "/nil", nil); strings.TrimSpace(rec.Body.String()) != `{"data":[]}` {
		t.Fatalf("nil slice: %s", rec.Body.String())
	}

	rec := do(t, r, "GET", "/paged?limit=10&offset=20&q=x", nil)
	if got := strings.TrimSpace(rec.Body.String()); got != `{"data":[1],"meta":{"total":45,"limit":10,"offset":20}}` {
		t.Fatalf("paged body: %s", got)
	}

	link := rec.Header().Get("Link")
	for _, want := range []string{
		`</paged?limit=10&offset=0&q=x>; rel="first"`,
		`</paged?limit=10&offset=10&q=x>; rel="prev"`,
		`</paged?limit=10&offset=30&q=x>; rel="next"`,
		`</paged?limit=10&offset=40&q=x>; rel="last"`,
	} {
		if !strings.Contains(link, want) {
			t.Errorf("Link %q missing %q", link, want)
		}
	}

	rec = do(t, r, "GET", "/paged?limit=500", nil, "Accept", "application/json")
	m := decode(t, rec)
	if rec.Code != 400 || m["errors"].([]any)[0].(map[string]any)["parameter"] != "limit" {
		t.Fatalf("bad limit: %d %v", rec.Code, m)
	}
}

func TestNoContentHasNoBody(t *testing.T) {
	r := sienna.New(sienna.WithLogger(quietLogger()))
	r.Delete("/x", func(w http.ResponseWriter, _ *http.Request) error { return sienna.NoContent(w) })

	if rec := do(t, r, "DELETE", "/x", nil); rec.Code != 204 || rec.Body.Len() != 0 {
		t.Fatalf("%d %q", rec.Code, rec.Body.String())
	}
}

type fakePages struct{}

func (fakePages) Render(w http.ResponseWriter, status int, page string, data any) error {
	p := data.(sienna.Problem)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err := io.WriteString(w, "<h1>"+page+" "+p.Title+"</h1>")

	return err
}

func TestErrorPageNegotiation(t *testing.T) {
	r := sienna.New(sienna.WithLogger(quietLogger()), sienna.WithErrorPage(fakePages{}, "error.html"))
	r.Get("/x", func(http.ResponseWriter, *http.Request) error { return sienna.Forbidden("no") })

	rec := do(t, r, "GET", "/x", nil, "Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	if rec.Code != 403 || rec.Body.String() != "<h1>error.html Forbidden</h1>" {
		t.Fatalf("html: %d %q", rec.Code, rec.Body.String())
	}

	rec = do(t, r, "GET", "/x", nil, "Accept", "application/json")
	if rec.Header().Get("Content-Type") != sienna.ProblemContentType {
		t.Fatalf("json: %s", rec.Header().Get("Content-Type"))
	}
}

func TestAdapt(t *testing.T) {
	std := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Std", "1")
			next.ServeHTTP(w, r)
		})
	}

	r := sienna.New(sienna.WithLogger(quietLogger()))
	r.Use(sienna.Adapt(std))
	r.API().Get("/x", func(http.ResponseWriter, *http.Request) error { return sienna.NotFound("gone") })

	rec := do(t, r, "GET", "/x", nil)
	if rec.Code != 404 || rec.Header().Get("X-Std") != "1" {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}
}

func TestStaticAndHealth(t *testing.T) {
	fsys := fstest.MapFS{
		"style.css":     {Data: []byte("body{}")},
		"dir/thing.txt": {Data: []byte("x")},
	}

	r := sienna.New(sienna.WithLogger(quietLogger()))
	r.Static("/assets/", fsys)
	r.Health("/healthz", sienna.HealthCheck{Name: "db", Check: func(context.Context) error { return errors.New("down") }})

	if rec := do(t, r, "GET", "/assets/style.css", nil); rec.Code != 200 || rec.Body.String() != "body{}" {
		t.Fatalf("static: %d", rec.Code)
	}

	if rec := do(t, r, "GET", "/assets/dir/", nil); rec.Code != 404 {
		t.Fatalf("listing: %d", rec.Code)
	}

	rec := do(t, r, "GET", "/healthz", nil)
	m := decode(t, rec)
	if rec.Code != 503 || m["code"] != "unhealthy" {
		t.Fatalf("health: %d %v", rec.Code, m)
	}
}

func listHandler(w http.ResponseWriter, _ *http.Request) error { return sienna.OK(w, nil) }

func TestRoutesIntrospection(t *testing.T) {
	r := sienna.New(sienna.WithLogger(quietLogger()))
	r.Use(sienna.Adapt(func(h http.Handler) http.Handler { return h }))
	r.Static("/assets/", fstest.MapFS{})
	r.Health("/healthz")
	r.Route("/api", func(api *sienna.Router) {
		api.API()
		api.Use(sienna.Chain())
		api.Get("/members", listHandler, sienna.Adapt(func(h http.Handler) http.Handler { return h }))
	})

	if got := r.Middleware(); len(got) != 1 || got[0] != "sienna.Adapt" {
		t.Fatalf("global middleware %v", got)
	}

	routes := r.Routes()
	if len(routes) != 3 {
		t.Fatalf("routes %+v", routes)
	}

	if routes[0].Kind != sienna.KindStatic || routes[0].Pattern != "GET /assets/" {
		t.Errorf("static %+v", routes[0])
	}

	if routes[1].Kind != sienna.KindHealth || routes[1].Pattern != "GET /healthz" || !routes[1].API {
		t.Errorf("health %+v", routes[1])
	}

	m := routes[2]
	if m.Pattern != "GET /api/members" || !m.API || m.Handler != "sienna_test.listHandler" ||
		strings.Join(m.Middleware, ",") != "sienna.Chain,sienna.Adapt" {
		t.Errorf("members %+v", m)
	}
}

func TestPaginatedExtra(t *testing.T) {
	r := sienna.New(sienna.WithLogger(quietLogger()))
	serve := func(path string, extra any) {
		r.Get(path, func(w http.ResponseWriter, req *http.Request) error {
			return sienna.Paginated(w, req, []int{1}, sienna.Page{Limit: 10, Total: 1, Extra: extra})
		})
	}

	serve("/sum", struct {
		Sum  int64    `json:"sum"`
		Tags []string `json:"tags,omitempty"`
	}{Sum: 7})
	serve("/nil", nil)
	serve("/empty", map[string]int{})
	serve("/array", []int{1})
	serve("/clash", map[string]int{"total": 2})

	for path, want := range map[string]string{
		"/sum":   `{"data":[1],"meta":{"total":1,"limit":10,"offset":0,"sum":7}}`,
		"/nil":   `{"data":[1],"meta":{"total":1,"limit":10,"offset":0}}`,
		"/empty": `{"data":[1],"meta":{"total":1,"limit":10,"offset":0}}`,
	} {
		if got := strings.TrimSpace(do(t, r, "GET", path, nil).Body.String()); got != want {
			t.Errorf("%s: %s", path, got)
		}
	}

	for _, path := range []string{"/array", "/clash"} {
		if rec := do(t, r, "GET", path, nil); rec.Code != http.StatusInternalServerError {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
}
