// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package server_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dusnm/sienna/server"
)

type closer struct{ closed *bool }

func (c closer) Close() error { *c.closed = true; return nil }

func TestUnixSocketGracefulShutdown(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "run", "app.sock")
	started := make(chan struct{})
	release := make(chan struct{})

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "done")
	})

	var closed bool
	srv := server.New(server.Config{
		Network:    server.Unix,
		SocketPath: sock,
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}, h)
	srv.OnShutdown(closer{&closed})

	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() { runErr <- srv.Run(ctx) }()
	<-srv.Ready()

	st, err := os.Stat(sock)
	if err != nil || st.Mode().Perm() != 0o660 {
		t.Fatalf("socket: %v %v", st, err)
	}

	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		},
	}}

	body := make(chan string, 1)
	go func() {
		resp, err := client.Get("http://unix/")
		if err != nil {
			body <- err.Error()
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		body <- string(b)
	}()

	<-started
	cancel() // shutdown begins while a request is in flight
	time.Sleep(50 * time.Millisecond)
	close(release)

	if got := <-body; got != "done" {
		t.Fatalf("in-flight request: %q", got)
	}

	if err := <-runErr; err != nil {
		t.Fatalf("run: %v", err)
	}

	if !closed {
		t.Fatal("closer not called")
	}

	if _, err := os.Stat(sock); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket not removed: %v", err)
	}
}

func TestRefusesToClobberNonSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := server.New(server.Config{Network: server.Unix, SocketPath: path}, http.NotFoundHandler())
	if err := srv.Run(context.Background()); err == nil {
		t.Fatal("expected error")
	}
}
