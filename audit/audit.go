// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

// Package audit records security-relevant events: who did what, from
// where, and whether it succeeded. It is separate from access logging and
// is meant to be written to its own, append-only destination.
//
// Audit events never contain request bodies, cookies or Authorization
// headers.
//
// Install the sink once, early in the global middleware stack:
//
//	r.Use(audit.Middleware(audit.NewSlogSink(auditLogger)))
//
// Mark routes whose every request should be audited:
//
//	r.Post("/members/{id}/remove", remove, audit.Action("member.remove"))
//
// Enrich or record events from handlers:
//
//	audit.Add(r.Context(), slog.String("member_id", id))
//	audit.Record(r.Context(), "auth.login", audit.Failure, "invalid credentials")
//
// The framework itself records authentication denials (auth package),
// untrusted proxies and rejected cross-origin requests (middleware
// package), and every 5xx response.
package audit

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/dusnm/sienna"
	"github.com/dusnm/sienna/internal/reqinfo"
)

// Outcome is the result of an audited action.
type Outcome string

const (
	Success Outcome = "success"
	Failure Outcome = "failure"
	Denied  Outcome = "denied"
)

// Event is a single audit record.
type Event struct {
	Time      time.Time
	Action    string
	Outcome   Outcome
	Reason    string
	Actor     string
	IP        string
	RequestID string
	Method    string
	Route     string
	Path      string
	Status    int
	Attrs     []slog.Attr
}

// Sink receives audit events.
type Sink interface {
	Write(ctx context.Context, e Event)
}

// SinkFunc adapts a function to a Sink.
type SinkFunc func(context.Context, Event)

// Write implements Sink.
func (f SinkFunc) Write(ctx context.Context, e Event) { f(ctx, e) }

// SlogSink writes events to a slog.Logger at info level with the message
// "audit". Use a dedicated logger (e.g. a JSON handler on its own file).
type SlogSink struct {
	Logger *slog.Logger
}

// NewSlogSink returns a Sink writing to l.
func NewSlogSink(l *slog.Logger) *SlogSink {
	return &SlogSink{Logger: l}
}

// Write implements Sink.
func (s *SlogSink) Write(ctx context.Context, e Event) {
	attrs := []slog.Attr{
		slog.Time("at", e.Time),
		slog.String("action", e.Action),
		slog.String("outcome", string(e.Outcome)),
	}

	add := func(k, v string) {
		if v != "" {
			attrs = append(attrs, slog.String(k, v))
		}
	}

	add("reason", e.Reason)
	add("actor", e.Actor)
	add("ip", e.IP)
	add("request_id", e.RequestID)
	add("method", e.Method)
	add("route", e.Route)
	add("path", e.Path)
	if e.Status != 0 {
		attrs = append(attrs, slog.Int("status", e.Status))
	}

	if len(e.Attrs) != 0 {
		attrs = append(attrs, slog.Attr{Key: "details", Value: slog.GroupValue(e.Attrs...)})
	}

	s.Logger.LogAttrs(ctx, slog.LevelInfo, "audit", attrs...)
}

type state struct {
	sink   Sink
	action string
	attrs  []slog.Attr
}

func stateFrom(ctx context.Context) *state {
	st, _ := reqinfo.From(ctx).Audit.(*state)

	return st
}

// Middleware installs sink for the request. After the handler returns it
// records the route's action (see Action) and any 5xx response.
func Middleware(sink Sink) sienna.Middleware {
	return func(next sienna.HandlerFunc) sienna.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) error {
			info := reqinfo.From(r.Context())
			st := &state{sink: sink}
			info.Audit = st

			defer func() {
				// A panic is a server error: record it, then let
				// middleware.Recover (or net/http) deal with it.
				if v := recover(); v != nil {
					action, outcome := "http.server_error", Failure
					if st.action != "" {
						action = st.action
					}

					emit(r.Context(), st, action, outcome, "panic", http.StatusInternalServerError)
					panic(v)
				}
			}()

			err := next(w, r)

			status := info.Status
			if err != nil {
				status = sienna.StatusOf(err)
			} else if status == 0 {
				status = http.StatusOK
			}

			switch {
			case st.action != "":
				outcome := Success
				reason := ""
				switch {
				case status == http.StatusUnauthorized || status == http.StatusForbidden:
					outcome = Denied
				case status >= 400:
					outcome = Failure
				}

				if err != nil {
					reason = clientReason(r, err, status)
				}

				emit(r.Context(), st, st.action, outcome, reason, status)
			case status >= 500 && status != sienna.StatusClientClosedRequest:
				emit(r.Context(), st, "http.server_error", Failure, http.StatusText(status), status)
			}

			return err
		}
	}
}

// clientReason returns a reason safe to store: the client-facing problem
// detail for 4xx and the status text for 5xx.
func clientReason(r *http.Request, err error, status int) string {
	if status >= 500 {
		return http.StatusText(status)
	}

	p := sienna.ProblemFromError(r, err)
	if p.Detail != "" {
		return p.Detail
	}

	return p.Title
}

// Action marks a route as audited under the given action name: an event is
// recorded for every request, with the outcome derived from the response
// status (2xx/3xx success, 401/403 denied, other 4xx/5xx failure).
//
// Action only sees requests that reach it. Place it before auth.Require
// in a route's middleware list if denied attempts should also be recorded
// under the action name; otherwise they are recorded only as
// auth.unauthenticated / auth.forbidden events (with the same route).
func Action(name string) sienna.Middleware {
	return func(next sienna.HandlerFunc) sienna.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) error {
			if st := stateFrom(r.Context()); st != nil {
				st.action = name
			} else {
				sienna.Logger(r.Context()).Warn(
					"audit.Action used without audit.Middleware; event will not be recorded",
					slog.String("action", name),
				)
			}

			return next(w, r)
		}
	}
}

// Add attaches attributes to the request's route-level audit event (see
// Action). It has no effect when the route is not audited.
func Add(ctx context.Context, attrs ...slog.Attr) {
	if st := stateFrom(ctx); st != nil {
		st.attrs = append(st.attrs, attrs...)
	}
}

// Record writes an event immediately, independently of the route-level
// event. It does nothing when audit.Middleware is not installed.
func Record(ctx context.Context, action string, outcome Outcome, reason string, attrs ...slog.Attr) {
	st := stateFrom(ctx)
	if st == nil {
		return
	}

	e := newEvent(ctx, action, outcome, reason, 0)
	e.Attrs = attrs
	st.sink.Write(ctx, e)
}

func emit(ctx context.Context, st *state, action string, outcome Outcome, reason string, status int) {
	e := newEvent(ctx, action, outcome, reason, status)
	e.Attrs = st.attrs
	st.sink.Write(ctx, e)
}

func newEvent(ctx context.Context, action string, outcome Outcome, reason string, status int) Event {
	info := reqinfo.From(ctx)
	e := Event{
		Time:      time.Now().UTC(),
		Action:    action,
		Outcome:   outcome,
		Reason:    reason,
		RequestID: info.RequestID,
		Method:    info.Method,
		Route:     info.Pattern,
		Path:      info.Path,
		Status:    status,
	}

	if info.ClientIP.IsValid() {
		e.IP = info.ClientIP.String()
	} else if info.RemoteAddr != "" && info.RemoteAddr != "@" {
		e.IP = info.RemoteAddr
	}

	if p, ok := info.Principal.(interface{ PrincipalID() string }); ok {
		e.Actor = p.PrincipalID()
	}

	return e
}
