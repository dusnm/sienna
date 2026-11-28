// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package sienna

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// StatusClientClosedRequest is the non-standard status used to report
// requests whose client went away before a response could be written.
// Nothing is sent to the client; it only appears in logs.
const StatusClientClosedRequest = 499

var (
	// ErrNotFound is returned when no route matches the request path.
	ErrNotFound = &HTTPError{Status: http.StatusNotFound}
	// ErrMethodNotAllowed is returned when the path matches a route but the
	// method does not. The Allow header is set by the router.
	ErrMethodNotAllowed = &HTTPError{Status: http.StatusMethodNotAllowed}
)

// HTTPError is an error with an HTTP status code and a client-safe
// message. Err holds the underlying cause, which is logged but never sent
// to the client.
type HTTPError struct {
	// Status is the HTTP status code.
	Status int
	// Code is a stable, machine-readable error code such as
	// "member_exists". It defaults to one derived from Status.
	Code string
	// Message is a human-readable explanation that is safe to show to the
	// client (the problem "detail"). Ignored for 5xx errors.
	Message string
	// Fields lists per-field problems, rendered as the "errors" member.
	Fields []FieldError
	// Header holds extra response headers, e.g. Retry-After.
	Header http.Header
	// Err is the internal cause.
	Err error
}

func (e *HTTPError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d %s", e.Status, http.StatusText(e.Status))
	if e.Message != "" {
		b.WriteString(": ")
		b.WriteString(e.Message)
	}

	if e.Err != nil {
		b.WriteString(": ")
		b.WriteString(e.Err.Error())
	}

	return b.String()
}

func (e *HTTPError) Unwrap() error {
	return e.Err
}

// WithCode returns a copy of e with the given machine-readable code.
func (e *HTTPError) WithCode(code string) *HTTPError {
	c := e.clone()
	c.Code = code

	return c
}

// WithHeader returns a copy of e that sets an extra response header.
func (e *HTTPError) WithHeader(key, value string) *HTTPError {
	c := e.clone()
	c.Header.Add(key, value)

	return c
}

// WithFields returns a copy of e carrying per-field problems.
func (e *HTTPError) WithFields(fields ...FieldError) *HTTPError {
	c := e.clone()
	c.Fields = append(c.Fields, fields...)

	return c
}

func (e *HTTPError) clone() *HTTPError {
	c := *e
	c.Header = e.Header.Clone()
	if c.Header == nil {
		c.Header = http.Header{}
	}

	c.Fields = append([]FieldError(nil), e.Fields...)

	return &c
}

// NewError returns an HTTPError with the given status and client message.
func NewError(status int, message string) *HTTPError {
	return &HTTPError{Status: status, Message: message}
}

// Wrap returns an HTTPError with the given status and client message that
// wraps err as its internal cause.
func Wrap(err error, status int, message string) *HTTPError {
	return &HTTPError{Status: status, Message: message, Err: err}
}

// BadRequest returns a 400 error.
func BadRequest(message string) *HTTPError {
	return NewError(http.StatusBadRequest, message)
}

// Unauthorized returns a 401 error.
func Unauthorized(message string) *HTTPError {
	return NewError(http.StatusUnauthorized, message)
}

// Forbidden returns a 403 error.
func Forbidden(message string) *HTTPError {
	return NewError(http.StatusForbidden, message)
}

// NotFound returns a 404 error.
func NotFound(message string) *HTTPError {
	return NewError(http.StatusNotFound, message)
}

// Conflict returns a 409 error.
func Conflict(message string) *HTTPError {
	return NewError(http.StatusConflict, message)
}

// Unprocessable returns a 422 error, optionally with per-field problems.
func Unprocessable(message string, fields ...FieldError) *HTTPError {
	return &HTTPError{
		Status:  http.StatusUnprocessableEntity,
		Code:    "validation_error",
		Message: message,
		Fields:  fields,
	}
}

// ServiceUnavailable returns a 503 error.
func ServiceUnavailable(message string) *HTTPError {
	return NewError(http.StatusServiceUnavailable, message)
}

// Internal returns a 500 error wrapping err. The cause is logged but the
// client only sees a generic message.
func Internal(err error) *HTTPError {
	return &HTTPError{Status: http.StatusInternalServerError, Err: err}
}

// StatusOf returns the HTTP status an error maps to.
func StatusOf(err error) int {
	if err == nil {
		return http.StatusOK
	}

	if he, ok := errors.AsType[*HTTPError](err); ok {
		return he.Status
	}

	if _, ok := asValidationError(err); ok {
		return http.StatusUnprocessableEntity
	}

	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return http.StatusRequestEntityTooLarge
	}

	switch {
	case errors.Is(err, context.Canceled):
		return StatusClientClosedRequest
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusServiceUnavailable
	}

	return http.StatusInternalServerError
}

// ErrorHandler writes the response for an error returned by a handler.
type ErrorHandler func(http.ResponseWriter, *http.Request, error)
