// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

//go:build !unix

package dev

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/dusnm/sienna/cmd/sienna/internal/project"
)

// Options configures Run.
type Options struct {
	Project  *project.Project
	Addr     string
	Args     []string
	Interval time.Duration
	Debounce time.Duration
	Stdout   io.Writer
	Stderr   io.Writer
}

// Run is not supported on this platform.
func Run(context.Context, Options) error {
	return errors.New("sienna dev is only supported on unix systems")
}
