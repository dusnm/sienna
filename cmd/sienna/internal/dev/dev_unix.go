// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

//go:build unix

package dev

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/dusnm/sienna/cmd/sienna/internal/project"
)

// Options configures Run.
type Options struct {
	Project  *project.Project
	Addr     string
	Args     []string // extra arguments passed to `serve`
	Interval time.Duration
	Debounce time.Duration
	Stdout   io.Writer
	Stderr   io.Writer
}

type runner struct {
	o   Options
	bin string
	cmd *exec.Cmd
	// exited is closed when the current process exits.
	exited chan struct{}
}

// Run builds and runs the app, rebuilding and restarting on changes, until
// ctx is cancelled.
func Run(ctx context.Context, o Options) error {
	if o.Interval == 0 {
		o.Interval = 500 * time.Millisecond
	}

	if o.Debounce == 0 {
		o.Debounce = 200 * time.Millisecond
	}

	r := &runner{o: o, bin: filepath.Join(o.Project.Root, ".sienna", "dev", o.Project.Name)}
	defer r.stop()

	snap, err := Scan(o.Project.Root)
	if err != nil {
		return err
	}

	r.log("watching %s (Ctrl-C to stop)", o.Project.Root)
	r.rebuild()

	tick := time.NewTicker(o.Interval)
	defer tick.Stop()

	var pending []string
	var lastChange time.Time
	for {
		select {
		case <-ctx.Done():
			r.log("stopping")
			return nil
		case <-tick.C:
		}

		next, err := Scan(o.Project.Root)
		if err != nil {
			r.log("scan: %v", err)
			continue
		}

		if changed := Changed(snap, next); len(changed) != 0 {
			pending = append(pending, changed...)
			lastChange = time.Now()
			snap = next
			continue
		}

		if len(pending) != 0 && time.Since(lastChange) >= o.Debounce {
			slices.Sort(pending)
			r.log("changed: %s", strings.Join(slices.Compact(pending), ", "))
			pending = nil
			r.rebuild()
		}
	}
}

func (r *runner) log(format string, args ...any) {
	fmt.Fprintf(r.o.Stderr, "\033[36m[sienna dev]\033[0m "+format+"\n", args...)
}

// rebuild builds into a temporary file and swaps the running process only
// when the build succeeds, so a broken edit keeps the last good version up.
func (r *runner) rebuild() {
	if err := os.MkdirAll(filepath.Dir(r.bin), 0o755); err != nil {
		r.log("%v", err)
		return
	}

	tmp := r.bin + ".new"
	start := time.Now()
	build := exec.Command("go", "build", "-o", tmp, ".")
	build.Dir = r.o.Project.Root
	build.Env = append(os.Environ(), "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		r.log("build failed (still running the previous version):\n%s", out)
		return
	}

	r.stop()
	if err := os.Rename(tmp, r.bin); err != nil {
		r.log("%v", err)
		return
	}

	r.log("built in %s", time.Since(start).Round(time.Millisecond))
	if err := r.start(); err != nil {
		r.log("start: %v", err)
	}
}

func (r *runner) start() error {
	env, err := project.LoadDotEnv(filepath.Join(r.o.Project.Root, ".env"))
	if err != nil {
		return err
	}

	env["APP_DEV"] = "1"
	if r.o.Addr != "" {
		env["APP_ADDR"] = r.o.Addr
	}

	cmd := exec.Command(r.bin, append([]string{"serve"}, r.o.Args...)...)
	cmd.Dir = r.o.Project.Root
	cmd.Env = project.Environ(env)
	cmd.Stdout = r.o.Stdout
	cmd.Stderr = r.o.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		return err
	}

	exited := make(chan struct{})
	go func() {
		err := cmd.Wait()
		close(exited)

		var ee *exec.ExitError
		if err != nil && !(errors.As(err, &ee) && !ee.Exited()) {
			r.log("app exited: %v (waiting for changes)", err)
		}
	}()

	r.cmd, r.exited = cmd, exited

	return nil
}

// stop sends SIGTERM to the app's process group, escalating to SIGKILL
// after 5 seconds.
func (r *runner) stop() {
	if r.cmd == nil || r.cmd.Process == nil {
		return
	}

	defer func() { r.cmd, r.exited = nil, nil }()

	select {
	case <-r.exited:
		return
	default:
	}

	pgid := -r.cmd.Process.Pid
	_ = syscall.Kill(pgid, syscall.SIGTERM)

	select {
	case <-r.exited:
	case <-time.After(5 * time.Second):
		r.log("app did not stop within 5s; killing it")
		_ = syscall.Kill(pgid, syscall.SIGKILL)
		<-r.exited
	}
}
