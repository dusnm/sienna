// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

// Package server runs an http.Handler on TCP or a unix socket with sane
// timeouts and graceful shutdown, over plain HTTP or TLS.
//
//	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
//	defer stop()
//
//	srv := server.New(server.Config{Network: server.Unix, SocketPath: "/run/app/app.sock"}, router)
//	srv.OnShutdown(db)
//	if err := srv.Run(ctx); err != nil { ... }
package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Network is the listener network.
type Network string

const (
	TCP  Network = "tcp"
	TCP4 Network = "tcp4"
	TCP6 Network = "tcp6"
	Unix Network = "unix"
)

// ErrUnsupportedNetwork is returned for unknown network names.
var ErrUnsupportedNetwork = errors.New("server: network must be one of tcp, tcp4, tcp6, unix")

// ParseNetwork parses a network name.
func ParseNetwork(s string) (Network, error) {
	switch n := Network(s); n {
	case TCP, TCP4, TCP6, Unix:
		return n, nil
	default:
		return "", ErrUnsupportedNetwork
	}
}

// Config configures a Server. Zero durations take the defaults noted.
type Config struct {
	// Network defaults to tcp.
	Network Network
	// Addr is the host:port for TCP networks. Defaults to "localhost:8080".
	Addr string
	// SocketPath is the socket file for the unix network.
	SocketPath string
	// SocketMode is applied to the socket file. Defaults to 0660 so that
	// a reverse proxy in the socket's group can connect.
	SocketMode fs.FileMode

	// TLSCertFile and TLSKeyFile, both set, serve HTTPS with that
	// certificate (a PEM chain, leaf first) and key. Both empty serve plain
	// HTTP, e.g. behind a reverse proxy that terminates TLS. The files are
	// read once, when Run starts.
	TLSCertFile string
	TLSKeyFile  string

	ReadHeaderTimeout time.Duration // default 10s
	ReadTimeout       time.Duration // default 30s
	WriteTimeout      time.Duration // default 60s
	IdleTimeout       time.Duration // default 120s
	ShutdownTimeout   time.Duration // default 15s
	MaxHeaderBytes    int           // default 64 KiB

	// Logger defaults to slog.Default().
	Logger *slog.Logger
}

func (c *Config) setDefaults() {
	def := func(d *time.Duration, v time.Duration) {
		if *d == 0 {
			*d = v
		}
	}

	if c.Network == "" {
		c.Network = TCP
	}

	if c.Addr == "" {
		c.Addr = "localhost:8080"
	}

	if c.SocketMode == 0 {
		c.SocketMode = 0o660
	}

	def(&c.ReadHeaderTimeout, 10*time.Second)
	def(&c.ReadTimeout, 30*time.Second)
	def(&c.WriteTimeout, 60*time.Second)
	def(&c.IdleTimeout, 120*time.Second)
	def(&c.ShutdownTimeout, 15*time.Second)

	if c.MaxHeaderBytes == 0 {
		c.MaxHeaderBytes = 64 << 10
	}

	if c.Logger == nil {
		c.Logger = slog.Default()
	}
}

// Server is an HTTP server with graceful shutdown.
type Server struct {
	cfg     Config
	handler http.Handler
	closers []io.Closer
	ready   chan net.Addr
}

// New creates a Server.
func New(cfg Config, h http.Handler) *Server {
	cfg.setDefaults()

	return &Server{cfg: cfg, handler: h, ready: make(chan net.Addr, 1)}
}

// OnShutdown registers resources closed after the HTTP server has shut
// down, in reverse registration order.
func (s *Server) OnShutdown(c ...io.Closer) {
	s.closers = append(s.closers, c...)
}

// Ready yields the listener address once the server is accepting
// connections. Useful in tests that listen on port 0.
func (s *Server) Ready() <-chan net.Addr {
	return s.ready
}

// Run listens and serves until ctx is cancelled, then shuts down
// gracefully: it stops accepting connections, waits up to ShutdownTimeout
// for in-flight requests, and closes the registered closers.
//
// Request contexts carry ctx's values but are not cancelled when ctx is,
// so in-flight requests can finish during shutdown.
func (s *Server) Run(ctx context.Context) error {
	tlsConfig, err := s.tlsConfig()
	if err != nil {
		return errors.Join(err, s.close())
	}

	ln, display, err := s.listen()
	if err != nil {
		return errors.Join(err, s.close())
	}

	if tlsConfig != nil {
		ln = tls.NewListener(ln, tlsConfig)
		display = "https" + display[len("http"):]
	}

	srv := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: s.cfg.ReadHeaderTimeout,
		ReadTimeout:       s.cfg.ReadTimeout,
		WriteTimeout:      s.cfg.WriteTimeout,
		IdleTimeout:       s.cfg.IdleTimeout,
		MaxHeaderBytes:    s.cfg.MaxHeaderBytes,
		TLSConfig:         tlsConfig,
		ErrorLog:          slog.NewLogLogger(s.cfg.Logger.Handler(), slog.LevelWarn),
		BaseContext: func(net.Listener) context.Context {
			return context.WithoutCancel(ctx)
		},
	}

	s.cfg.Logger.Info("starting the http server", slog.String("listen", display))

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	s.ready <- ln.Addr()

	select {
	case err := <-errc:
		// Serve failed before shutdown was requested.
		return errors.Join(err, s.close())
	case <-ctx.Done():
	}

	s.cfg.Logger.Info("shutting down the http server")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), s.cfg.ShutdownTimeout)
	defer cancel()

	err = srv.Shutdown(shutdownCtx)
	if serveErr := <-errc; !errors.Is(serveErr, http.ErrServerClosed) {
		err = errors.Join(err, serveErr)
	}

	return errors.Join(err, s.close())
}

// ErrTLSConfig is returned when only one of TLSCertFile and TLSKeyFile is
// set.
var ErrTLSConfig = errors.New("server: TLSCertFile and TLSKeyFile must be set together")

// tlsConfig loads the certificate; nil without one (plain HTTP).
func (s *Server) tlsConfig() (*tls.Config, error) {
	cert, key := s.cfg.TLSCertFile, s.cfg.TLSKeyFile
	if cert == "" && key == "" {
		return nil, nil
	}

	if cert == "" || key == "" {
		return nil, ErrTLSConfig
	}

	pair, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		return nil, fmt.Errorf("server: loading the TLS certificate: %w", err)
	}

	return &tls.Config{
		Certificates: []tls.Certificate{pair},
		MinVersion:   tls.VersionTLS12,
		NextProtos:   []string{"h2", "http/1.1"},
	}, nil
}

func (s *Server) listen() (net.Listener, string, error) {
	if s.cfg.Network != Unix {
		ln, err := net.Listen(string(s.cfg.Network), s.cfg.Addr)
		if err != nil {
			return nil, "", err
		}

		return ln, "http://" + ln.Addr().String(), nil
	}

	path := s.cfg.SocketPath
	if path == "" {
		return nil, "", errors.New("server: SocketPath is required for the unix network")
	}

	// sockaddr_un.sun_path is 108 bytes on Linux (104 on BSDs), including
	// the terminating NUL; longer paths fail with an opaque EINVAL.
	if len(path) > 103 {
		return nil, "", fmt.Errorf("server: socket path %q is too long (%d bytes, max 103)", path, len(path))
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, "", err
	}

	// Remove a stale socket left behind by a crash. Refuse to remove
	// anything that isn't a socket.
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&fs.ModeSocket == 0 {
			return nil, "", fmt.Errorf("server: %s exists and is not a socket", path)
		}

		if err := os.Remove(path); err != nil {
			return nil, "", err
		}
	}

	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, "", err
	}

	if err := os.Chmod(path, s.cfg.SocketMode); err != nil {
		_ = ln.Close()
		return nil, "", err
	}

	return ln, "unix+http://" + path, nil
}

func (s *Server) close() error {
	var errs []error
	for i := len(s.closers) - 1; i >= 0; i-- {
		errs = append(errs, s.closers[i].Close())
	}

	return errors.Join(errs...)
}
