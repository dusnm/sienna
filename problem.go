// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package sienna

import (
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"strings"

	"github.com/dusnm/sienna/internal/reqinfo"
)

// ProblemContentType is the media type of RFC 9457 problem details.
const ProblemContentType = "application/problem+json"

// FieldError describes a problem with a single input field. Exactly one of
// Pointer (an RFC 6901 JSON Pointer into the request body, e.g. "/link")
// or Parameter (a query or form parameter name) should be set.
type FieldError struct {
	Pointer   string `json:"pointer,omitempty"`
	Parameter string `json:"parameter,omitempty"`
	Detail    string `json:"detail"`
}

// ValidationError collects field problems. It maps to a 422 response.
//
//	var v sienna.ValidationError
//	if d.Link == "" {
//		v.Add("/link", "is required")
//	}
//	return v.Err()
type ValidationError struct {
	Fields []FieldError
}

// Add records a problem for the body field at the JSON Pointer ptr.
func (v *ValidationError) Add(ptr, detail string) {
	v.Fields = append(v.Fields, FieldError{Pointer: ptr, Detail: detail})
}

// AddParam records a problem for a query or form parameter.
func (v *ValidationError) AddParam(name, detail string) {
	v.Fields = append(v.Fields, FieldError{Parameter: name, Detail: detail})
}

// Err returns v as an error, or nil when no problems were recorded.
func (v *ValidationError) Err() error {
	if v == nil || len(v.Fields) == 0 {
		return nil
	}

	return v
}

func (v *ValidationError) Error() string {
	parts := make([]string, 0, len(v.Fields))
	for _, f := range v.Fields {
		name := f.Pointer
		if name == "" {
			name = f.Parameter
		}

		parts = append(parts, name+": "+f.Detail)
	}

	return "validation failed: " + strings.Join(parts, "; ")
}

func asValidationError(err error) (*ValidationError, bool) {
	return errors.AsType[*ValidationError](err)
}

// Problem is an RFC 9457 problem details object.
//
// Code, RequestID and Errors are extension members; arbitrary further
// members can be put in Extensions. All of them are serialized at the top
// level of the JSON object, as the RFC requires.
type Problem struct {
	Type       string
	Title      string
	Status     int
	Detail     string
	Instance   string
	Code       string
	RequestID  string
	Errors     []FieldError
	Extensions map[string]any
}

// MarshalJSON implements json.Marshaler.
func (p Problem) MarshalJSON() ([]byte, error) {
	m := make(map[string]any, len(p.Extensions)+8)
	for k, v := range p.Extensions {
		m[k] = v
	}

	m["type"] = p.Type
	if m["type"] == "" {
		m["type"] = "about:blank"
	}

	m["title"] = p.Title
	m["status"] = p.Status
	if p.Detail != "" {
		m["detail"] = p.Detail
	}

	if p.Instance != "" {
		m["instance"] = p.Instance
	}

	if p.Code != "" {
		m["code"] = p.Code
	}

	if p.RequestID != "" {
		m["request_id"] = p.RequestID
	}

	if len(p.Errors) != 0 {
		m["errors"] = p.Errors
	}

	return json.Marshal(m)
}

// ProblemFromError builds the problem details for err. Internal causes are
// never exposed: 5xx problems carry a generic detail.
func ProblemFromError(r *http.Request, err error) Problem {
	return problemFromError(r, err, "")
}

func problemFromError(r *http.Request, err error, typeBase string) Problem {
	status := StatusOf(err)
	p := Problem{
		Title:     http.StatusText(status),
		Status:    status,
		Instance:  r.URL.Path,
		RequestID: reqinfo.From(r.Context()).RequestID,
	}

	if p.Title == "" {
		p.Title = "Error"
	}

	he, isHTTP := errors.AsType[*HTTPError](err)
	if isHTTP {
		p.Code = he.Code
		p.Errors = he.Fields
		if status < 500 {
			p.Detail = he.Message
		}
	}

	if ve, ok := asValidationError(err); ok && !isHTTP {
		p.Code = "validation_error"
		p.Detail = "The request failed validation."
		p.Errors = ve.Fields
	}

	if p.Code == "" {
		p.Code = codeFromStatus(status)
	}

	switch {
	case status >= 500:
		if p.Detail == "" && status == http.StatusInternalServerError {
			p.Detail = "An internal error occurred."
		}
	case status == http.StatusRequestEntityTooLarge && p.Detail == "":
		p.Detail = "The request body is too large."
	}

	if typeBase != "" {
		p.Type = typeBase + p.Code
	}

	return p
}

func codeFromStatus(status int) string {
	text := http.StatusText(status)
	if text == "" {
		return "error"
	}

	var b strings.Builder
	for _, r := range strings.ToLower(text) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-':
			b.WriteByte('_')
		}
	}

	return b.String()
}

// WriteProblem writes p as application/problem+json.
func WriteProblem(w http.ResponseWriter, p Problem) error {
	return writeJSON(w, ProblemContentType, p.Status, p)
}

// PageRenderer renders HTML pages. *render.Renderer implements it.
type PageRenderer interface {
	Render(w http.ResponseWriter, status int, page string, data any) error
}

type defaultErrorHandler struct {
	cfg *config
}

func newDefaultErrorHandler(cfg *config) *defaultErrorHandler {
	return &defaultErrorHandler{cfg: cfg}
}

// Handle implements ErrorHandler.
func (h *defaultErrorHandler) Handle(w http.ResponseWriter, r *http.Request, err error) {
	info := reqinfo.From(r.Context())
	status := StatusOf(err)
	logger := info.Logger
	if logger == nil {
		logger = slog.Default()
	}

	attrs := []slog.Attr{
		slog.Int("status", status),
		slog.String("method", r.Method),
		slog.String("path", r.URL.Path),
	}

	if info.Pattern != "" {
		attrs = append(attrs, slog.String("route", info.Pattern))
	}

	if info.RequestID != "" {
		attrs = append(attrs, slog.String("request_id", info.RequestID))
	}

	attrs = append(attrs, slog.Any("error", err))
	level := slog.LevelDebug
	if status >= 500 && status != StatusClientClosedRequest {
		level = slog.LevelError
	}

	logger.LogAttrs(r.Context(), level, "request failed", attrs...)

	if status == StatusClientClosedRequest {
		return
	}

	if info.Wrote {
		logger.LogAttrs(
			r.Context(),
			slog.LevelWarn,
			"error returned after the response was started; nothing more can be sent",
			attrs...,
		)

		return
	}

	if he, ok := errors.AsType[*HTTPError](err); ok {
		for k, vs := range he.Header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
	}

	if status == http.StatusUnauthorized && w.Header().Get("WWW-Authenticate") == "" {
		for _, c := range info.Challenges {
			w.Header().Add("WWW-Authenticate", c)
		}
	}

	p := problemFromError(r, err, h.cfg.problemTypeBase)

	// Discard anything a failed handler may have set.
	w.Header().Del("Content-Length")
	w.Header().Del("Content-Encoding")

	switch negotiate(r, info.API, h.cfg.pages != nil) {
	case formatJSON:
		if werr := WriteProblem(w, p); werr != nil {
			logger.Error("writing problem response", slog.Any("error", werr))
		}
	case formatHTML:
		if rerr := h.cfg.pages.Render(w, status, h.cfg.errorPage, p); rerr != nil {
			logger.Error("rendering error page", slog.Any("error", rerr))
			if !info.Wrote {
				writeText(w, p)
			}
		}
	default:
		writeText(w, p)
	}
}

func writeText(w http.ResponseWriter, p Problem) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(p.Status)

	msg := p.Title
	if p.Detail != "" {
		msg += ": " + p.Detail
	}

	_, _ = w.Write([]byte(msg + "\n"))
}

type format int

const (
	formatText format = iota
	formatJSON
	formatHTML
)

// negotiate picks the error response format. API routes always get JSON.
// Otherwise the Accept header decides, preferring HTML when an error page
// is configured.
func negotiate(r *http.Request, api, havePages bool) format {
	if api {
		return formatJSON
	}

	var html, json bool
	for part := range strings.SplitSeq(r.Header.Get("Accept"), ",") {
		mt, _, err := mime.ParseMediaType(strings.TrimSpace(part))
		if err != nil {
			continue
		}

		switch {
		case mt == "text/html" || mt == "application/xhtml+xml":
			html = true
		case mt == "application/json" || strings.HasSuffix(mt, "+json"):
			json = true
		}
	}

	switch {
	case html && havePages:
		return formatHTML
	case json:
		return formatJSON
	case havePages:
		return formatHTML
	default:
		return formatText
	}
}
