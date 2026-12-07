// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package sienna

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
)

// JSONContentType is the content type of JSON responses.
const JSONContentType = "application/json; charset=utf-8"

var bufPool = sync.Pool{
	New: func() any { return new(bytes.Buffer) },
}

// GetBuffer returns an empty buffer from a shared pool.
func GetBuffer() *bytes.Buffer {
	buf := bufPool.Get().(*bytes.Buffer)
	buf.Reset()

	return buf
}

// PutBuffer returns buf to the pool. Very large buffers are dropped.
func PutBuffer(buf *bytes.Buffer) {
	if buf.Cap() > 1<<20 {
		return
	}

	bufPool.Put(buf)
}

// writeJSON encodes v fully before touching the response, so an encoding
// failure becomes a proper 500 instead of a truncated 200.
func writeJSON(w http.ResponseWriter, contentType string, status int, v any) error {
	buf := GetBuffer()
	defer PutBuffer(buf)

	if err := json.NewEncoder(buf).Encode(v); err != nil {
		return Internal(fmt.Errorf("encoding json response: %w", err))
	}

	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Content-Length", strconv.Itoa(buf.Len()))
	w.WriteHeader(status)
	_, err := w.Write(buf.Bytes())

	return err
}

// JSON writes v as-is (no envelope) with the given status. Prefer OK,
// Created and friends for API responses; use JSON for formats you don't
// control.
func JSON(w http.ResponseWriter, status int, v any) error {
	return writeJSON(w, JSONContentType, status, v)
}

// Envelope is the shape of every successful JSON API response body.
type Envelope struct {
	Data any   `json:"data"`
	Meta *Meta `json:"meta,omitempty"`
}

// Meta carries pagination facts. It is only present on paginated lists.
// Extra's fields follow total, limit and offset in the same object.
type Meta struct {
	Total  int `json:"total"`
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
	Extra  any `json:"-"`
}

// MarshalJSON writes total, limit and offset, then Extra's fields. Extra
// must encode as a JSON object (or null) and may not use those three names.
func (m Meta) MarshalJSON() ([]byte, error) {
	type facts Meta

	b, err := json.Marshal(facts(m))
	if err != nil || m.Extra == nil {
		return b, err
	}

	e, err := json.Marshal(m.Extra)
	if err != nil {
		return nil, err
	}

	if string(e) == "null" {
		return b, nil
	}

	var fields map[string]json.RawMessage
	if len(e) == 0 || e[0] != '{' || json.Unmarshal(e, &fields) != nil {
		return nil, errors.New("sienna: Page.Extra must encode as a JSON object")
	}

	for _, k := range []string{"total", "limit", "offset"} {
		if _, ok := fields[k]; ok {
			return nil, fmt.Errorf("sienna: Page.Extra can't set %q", k)
		}
	}

	if len(fields) == 0 {
		return b, nil
	}

	// Both are compact objects: drop b's closing brace and e's opening one.
	out := append(b[:len(b)-1:len(b)-1], ',')

	return append(out, e[1:]...), nil
}

// Page describes one page of a paginated collection. Extra, when set, adds
// fields to the response's meta, such as sums over the whole collection;
// it must encode as a JSON object.
type Page struct {
	Limit  int
	Offset int
	Total  int
	Extra  any
}

// normalize turns nil slices and maps into empty ones so they encode as
// [] and {} rather than null.
func normalize(v any) any {
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice:
		if rv.IsNil() {
			return reflect.MakeSlice(rv.Type(), 0, 0).Interface()
		}
	case reflect.Map:
		if rv.IsNil() {
			return reflect.MakeMap(rv.Type()).Interface()
		}
	}

	return v
}

// OK writes 200 with {"data": data}.
func OK(w http.ResponseWriter, data any) error {
	return JSON(w, http.StatusOK, Envelope{Data: normalize(data)})
}

// Created writes 201 with {"data": data} and, when location is not empty,
// a Location header pointing at the new resource.
func Created(w http.ResponseWriter, location string, data any) error {
	if location != "" {
		w.Header().Set("Location", location)
	}

	return JSON(w, http.StatusCreated, Envelope{Data: normalize(data)})
}

// Accepted writes 202 with {"data": data}.
func Accepted(w http.ResponseWriter, data any) error {
	return JSON(w, http.StatusAccepted, Envelope{Data: normalize(data)})
}

// NoContent writes 204 with no body.
func NoContent(w http.ResponseWriter) error {
	w.WriteHeader(http.StatusNoContent)

	return nil
}

// Paginated writes 200 with {"data": items, "meta": {...}} and an RFC 8288
// Link header with first, prev, next and last relations.
func Paginated(w http.ResponseWriter, r *http.Request, items any, p Page) error {
	if links := paginationLinks(r.URL, p); links != "" {
		w.Header().Set("Link", links)
	}

	return JSON(w, http.StatusOK, Envelope{
		Data: normalize(items),
		Meta: &Meta{Total: p.Total, Limit: p.Limit, Offset: p.Offset, Extra: p.Extra},
	})
}

func paginationLinks(u *url.URL, p Page) string {
	if p.Limit <= 0 {
		return ""
	}

	link := func(offset int, rel string) string {
		q := u.Query()
		q.Set("limit", strconv.Itoa(p.Limit))
		q.Set("offset", strconv.Itoa(offset))
		ref := url.URL{Path: u.Path, RawQuery: q.Encode()}

		return fmt.Sprintf("<%s>; rel=%q", ref.String(), rel)
	}

	links := []string{link(0, "first")}
	if p.Offset > 0 {
		links = append(links, link(max(0, p.Offset-p.Limit), "prev"))
	}

	if p.Offset+p.Limit < p.Total {
		links = append(links, link(p.Offset+p.Limit, "next"))
	}

	last := 0
	if p.Total > 0 {
		last = ((p.Total - 1) / p.Limit) * p.Limit
	}

	links = append(links, link(last, "last"))

	return strings.Join(links, ", ")
}

// ParsePage reads the limit and offset query parameters. A missing limit
// defaults to defaultLimit; limits above maxLimit are rejected.
func ParsePage(r *http.Request, defaultLimit, maxLimit int) (Page, error) {
	var v ValidationError
	q := r.URL.Query()
	p := Page{Limit: defaultLimit}

	parse := func(name string, dst *int, lo, hi int) {
		raw := q.Get(name)
		if raw == "" {
			return
		}

		n, err := strconv.Atoi(raw)
		if err != nil || n < lo || n > hi {
			v.AddParam(name, fmt.Sprintf("must be an integer between %d and %d", lo, hi))
			return
		}

		*dst = n
	}

	parse("limit", &p.Limit, 1, maxLimit)
	parse("offset", &p.Offset, 0, math.MaxInt32)

	if len(v.Fields) != 0 {
		return p, BadRequest("Invalid pagination parameters.").WithFields(v.Fields...)
	}

	return p, nil
}

// Text writes a plain text response.
func Text(w http.ResponseWriter, status int, s string) error {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, err := io.WriteString(w, s)

	return err
}

// Redirect replies with a redirect. It returns nil so handlers can
// `return sienna.Redirect(...)`.
func Redirect(w http.ResponseWriter, r *http.Request, url string, status int) error {
	http.Redirect(w, r, url, status)

	return nil
}

// Validator is implemented by request payloads that can validate
// themselves. Validate should return a *ValidationError (422 with field
// details) or any other error, whose message is shown to the client as a
// 422 detail.
type Validator interface {
	Validate() error
}

// DecodeJSON decodes a JSON request body of at most maxBytes into a T and
// validates it when T implements Validator.
//
// It fails with 415 for a non-JSON content type, 413 when the body is too
// large, 400 for malformed JSON, unknown fields or type mismatches, and 422
// for validation failures.
func DecodeJSON[T any](r *http.Request, maxBytes int64) (T, error) {
	var v T

	ct := r.Header.Get("Content-Type")
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil || (mt != "application/json" && !strings.HasSuffix(mt, "+json")) {
		return v, NewError(http.StatusUnsupportedMediaType, "Content-Type must be application/json.")
	}

	if r.Body == nil {
		return v, BadRequest("The request body is empty.")
	}

	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBytes))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&v); err != nil {
		return v, decodeError(err)
	}

	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if mbe, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return v, decodeError(mbe)
		}

		return v, BadRequest("The request body must contain a single JSON value.")
	}

	return v, validate(&v)
}

// validate runs Validate on *v or v, whichever implements Validator.
func validate[T any](v *T) error {
	val, ok := any(v).(Validator)
	if !ok {
		val, ok = any(*v).(Validator)
	}

	if !ok {
		return nil
	}

	err := val.Validate()
	if err == nil {
		return nil
	}

	if _, ok := asValidationError(err); ok {
		return err
	}

	if _, ok := errors.AsType[*HTTPError](err); ok {
		return err
	}

	return Unprocessable(err.Error())
}

func decodeError(err error) error {
	if mbe, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return Wrap(
			mbe,
			http.StatusRequestEntityTooLarge,
			fmt.Sprintf("The request body must not exceed %d bytes.", mbe.Limit),
		)
	}

	if se, ok := errors.AsType[*json.SyntaxError](err); ok {
		return Wrap(se, http.StatusBadRequest, fmt.Sprintf("Malformed JSON at offset %d.", se.Offset))
	}

	if te, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		return Wrap(te, http.StatusBadRequest, "The request body contains a value of the wrong type.").
			WithFields(FieldError{
				Pointer: dottedToPointer(te.Field),
				Detail:  fmt.Sprintf("must be of type %s", jsonTypeName(te.Type)),
			})
	}

	if errors.Is(err, io.EOF) {
		return BadRequest("The request body is empty.")
	}

	if errors.Is(err, io.ErrUnexpectedEOF) {
		return Wrap(err, http.StatusBadRequest, "Malformed JSON: unexpected end of input.")
	}

	if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		name, _ = strconv.Unquote(name)

		return Wrap(err, http.StatusBadRequest, "The request body contains an unknown field.").
			WithFields(FieldError{Pointer: dottedToPointer(name), Detail: "is not a known field"})
	}

	return Wrap(err, http.StatusBadRequest, "The request body could not be decoded.")
}

// dottedToPointer converts encoding/json's dotted field path to an RFC 6901
// JSON Pointer.
func dottedToPointer(field string) string {
	if field == "" {
		return ""
	}

	segs := strings.Split(field, ".")
	for i, s := range segs {
		s = strings.ReplaceAll(s, "~", "~0")
		segs[i] = strings.ReplaceAll(s, "/", "~1")
	}

	return "/" + strings.Join(segs, "/")
}

func jsonTypeName(t reflect.Type) string {
	if t == nil {
		return "unknown"
	}

	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return "number"
	case reflect.Slice, reflect.Array:
		return "array"
	default:
		return "object"
	}
}

// DecodeForm parses a URL-encoded or multipart form body of at most
// maxBytes and returns the combined query and body values.
func DecodeForm(r *http.Request, maxBytes int64) (url.Values, error) {
	if r.Body != nil {
		r.Body = http.MaxBytesReader(nil, r.Body, maxBytes)
	}

	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var err error
	if mt == "multipart/form-data" {
		err = r.ParseMultipartForm(maxBytes)
	} else {
		err = r.ParseForm()
	}

	if err != nil {
		if mbe, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return nil, decodeError(mbe)
		}

		return nil, Wrap(err, http.StatusBadRequest, "The form could not be parsed.")
	}

	return r.Form, nil
}
