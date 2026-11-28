// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

// Package cli implements the sienna command line.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/dusnm/sienna"
	"github.com/dusnm/sienna/cmd/sienna/internal/build"
	"github.com/dusnm/sienna/cmd/sienna/internal/dev"
	"github.com/dusnm/sienna/cmd/sienna/internal/generate"
	"github.com/dusnm/sienna/cmd/sienna/internal/project"
	"github.com/dusnm/sienna/cmd/sienna/internal/scaffold"
)

// IO holds the process streams and build-time version.
type IO struct {
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	Version string
	// Dir is the working directory; empty means the process's.
	Dir string
}

// Command is a CLI subcommand.
type Command string

const (
	cmdInit    Command = "init"
	cmdNew     Command = "new"
	cmdDev     Command = "dev"
	cmdRoutes  Command = "routes"
	cmdBuild   Command = "build"
	cmdVersion Command = "version"
	cmdHelp    Command = "help"
)

var commands = []Command{cmdInit, cmdNew, cmdDev, cmdRoutes, cmdBuild, cmdVersion, cmdHelp}

func (c Command) synopsis() string {
	switch c {
	case cmdInit:
		return "init [flags] <module> [dir]   create a new project"
	case cmdNew:
		return "new <kind> <name> [flags]     generate a handler, page, middleware or authenticator"
	case cmdDev:
		return "dev [flags] [-- serve args]   run the app, rebuilding and restarting on changes"
	case cmdRoutes:
		return "routes [--json]               list the app's routes"
	case cmdBuild:
		return "build [flags]                 build static binaries (and deployment files)"
	case cmdVersion:
		return "version                       print the sienna version"
	case cmdHelp:
		return "help [command]                show help"
	}

	return string(c)
}

func usage(w io.Writer, version string) {
	fmt.Fprintf(w, "sienna %s, the sienna web framework tool\n", version)
	fmt.Fprintln(w, "Copyright (C) 2026 Dušan Mitrović, licensed under the GNU LGPL v3 only")
	fmt.Fprintln(w, "\nUsage: sienna <command> [arguments]\n\nCommands:")
	for _, c := range commands {
		fmt.Fprintf(w, "  %s\n", c.synopsis())
	}

	fmt.Fprintln(w, "\nRun `sienna <command> -h` for a command's flags.")
}

// Run executes the command line and returns the exit code.
func Run(args []string, io IO) int {
	version := project.Version(io.Version)
	if len(args) == 0 {
		usage(io.Stderr, version)
		return 2
	}

	c := &ctx{IO: io, version: version}

	var err error
	switch Command(args[0]) {
	case cmdInit:
		err = c.init(args[1:])
	case cmdNew:
		err = c.new(args[1:])
	case cmdDev:
		err = c.dev(args[1:])
	case cmdRoutes:
		err = c.routes(args[1:])
	case cmdBuild:
		err = c.build(args[1:])
	case cmdVersion:
		fmt.Fprintln(io.Stdout, version)
	case cmdHelp, "-h", "--help":
		if len(args) > 1 && Command(args[1]) != cmdHelp {
			return Run([]string{args[1], "-h"}, io)
		}

		usage(io.Stdout, version)
	default:
		fmt.Fprintf(io.Stderr, "sienna: unknown command %q\n\n", args[0])
		usage(io.Stderr, version)

		return 2
	}

	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage):
		return 2
	default:
		fmt.Fprintln(io.Stderr, "sienna:", err)
		return 1
	}
}

var errUsage = errors.New("usage error")

type ctx struct {
	IO
	version string
}

func (c *ctx) logf(format string, args ...any) {
	fmt.Fprintf(c.Stdout, format+"\n", args...)
}

func (c *ctx) dir() string {
	if c.Dir != "" {
		return c.Dir
	}

	wd, _ := os.Getwd()

	return wd
}

func (c *ctx) flagSet(name, args, desc string) *flag.FlagSet {
	fs := flag.NewFlagSet("sienna "+name, flag.ContinueOnError)
	fs.SetOutput(c.Stderr)
	fs.Usage = func() {
		fmt.Fprintf(c.Stderr, "Usage: sienna %s %s\n\n%s\n", name, args, desc)
		if hasFlags(fs) {
			fmt.Fprintln(c.Stderr, "\nFlags:")
			fs.PrintDefaults()
		}
	}

	return fs
}

func hasFlags(fs *flag.FlagSet) bool {
	n := 0
	fs.VisitAll(func(*flag.Flag) { n++ })

	return n > 0
}

// parse parses flags that may be interleaved with positional arguments,
// stopping at "--". It returns the positional arguments and anything after
// "--".
func parse(fs *flag.FlagSet, args []string) (pos, rest []string, err error) {
	for i, a := range args {
		if a == "--" {
			rest = args[i+1:]
			args = args[:i]

			break
		}
	}

	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, nil, err
			}

			return nil, nil, errUsage
		}

		args = fs.Args()
		if len(args) == 0 {
			return pos, rest, nil
		}

		pos = append(pos, args[0])
		args = args[1:]
	}
}

func (c *ctx) findProject() (*project.Project, error) {
	return project.Find(c.dir())
}

func (c *ctx) init(args []string) error {
	fs := c.flagSet("init", "[flags] <module> [dir]",
		"Create a new sienna project. dir defaults to the last element of the module path.")
	kind := fs.String("kind", project.KindFull, "project kind: web (HTML pages), api (JSON API) or full (both)")
	name := fs.String("name", "", "application name (binary, socket and service name); derived from the module by default")
	replace := fs.String("replace", "", "path to a local sienna checkout to use via a go.mod replace directive")
	version := fs.String("version", "", "sienna version to require (default: this binary's version)")
	noTidy := fs.Bool("no-tidy", false, "skip go mod tidy")
	noGit := fs.Bool("no-git", false, "skip git init")
	force := fs.Bool("force", false, "allow scaffolding into a non-empty directory")

	pos, _, err := parse(fs, args)
	if err != nil {
		return err
	}

	if len(pos) < 1 || len(pos) > 2 {
		fs.Usage()
		return errUsage
	}

	module := pos[0]
	dir := project.NameFromModule(module)
	if len(pos) == 2 {
		dir = pos[1]
	}

	if !filepath.IsAbs(dir) {
		dir = filepath.Join(c.dir(), dir)
	}

	if *name == "" {
		*name = project.NameFromModule(module)
	}

	if *version == "" {
		*version = c.version
	}

	if err := scaffold.Init(scaffold.Options{
		Module:  module,
		Dir:     dir,
		Name:    *name,
		Kind:    *kind,
		Version: *version,
		Replace: *replace,
		Tidy:    !*noTidy,
		Git:     !*noGit,
		Force:   *force,
		Log:     c.logf,
	}); err != nil {
		return err
	}

	rel, err := filepath.Rel(c.dir(), dir)
	if err != nil || strings.HasPrefix(rel, "..") {
		rel = dir
	}

	c.logf("\nNext steps:\n\n  cd %s\n  sienna dev\n\n.env holds freshly generated secrets and is git-ignored.", rel)

	return nil
}

func (c *ctx) new(args []string) error {
	fs := c.flagSet("new", "<kind> <name> [flags]", "Generate code in the current project. Kinds:\n\n"+
		"  handler <pkg>/<func>   pkg/handlers/<pkg>/<func>.go + test, route added to pkg/app/routes.go\n"+
		"  page <name>            templates/<name>.html + handler + test, route added\n"+
		"  middleware <name>      pkg/mw/<name>.go + test\n"+
		"  authenticator <name>   pkg/identity/<name>.go + test\n\n"+
		"Examples:\n\n"+
		"  sienna new handler members/list --api\n"+
		"  sienna new handler members/create --api --method POST --path /members\n"+
		"  sienna new page about")
	method := fs.String("method", "GET", "HTTP method (handler)")
	path := fs.String("path", "", "route path (handler, page); API paths are relative to /api/v1")
	api := fs.Bool("api", false, "register the handler in the JSON API group (handler)")
	force := fs.Bool("force", false, "overwrite existing files")

	pos, _, err := parse(fs, args)
	if err != nil {
		return err
	}

	if len(pos) != 2 {
		fs.Usage()
		return errUsage
	}

	p, err := c.findProject()
	if err != nil {
		return err
	}

	return generate.New(generate.Options{
		Project: p,
		Kind:    pos[0],
		Name:    pos[1],
		Method:  *method,
		Path:    *path,
		API:     *api,
		Force:   *force,
		Log:     c.logf,
	})
}

func (c *ctx) dev(args []string) error {
	fs := c.flagSet("dev", "[flags] [-- serve args]",
		"Build and run the app with .env loaded and APP_DEV=1, rebuilding and restarting when\n"+
			"Go files, go.mod or .env change. Templates and assets are read from disk in\n"+
			"development, so editing them needs no restart.")
	addr := fs.String("addr", "", "override APP_ADDR")

	pos, rest, err := parse(fs, args)
	if err != nil {
		return err
	}

	if len(pos) != 0 {
		fs.Usage()
		return errUsage
	}

	p, err := c.findProject()
	if err != nil {
		return err
	}

	sigctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return dev.Run(sigctx, dev.Options{
		Project: p,
		Addr:    *addr,
		Args:    rest,
		Stdout:  c.Stdout,
		Stderr:  c.Stderr,
	})
}

// RouteTable mirrors the JSON written by a scaffolded app's `routes --json`.
type RouteTable struct {
	Middleware []string           `json:"middleware"`
	Routes     []sienna.RouteInfo `json:"routes"`
}

func (c *ctx) routes(args []string) error {
	fs := c.flagSet("routes", "[--json]", "List the app's routes by running `go run . routes --json` in the project.")
	asJSON := fs.Bool("json", false, "print JSON")

	pos, _, err := parse(fs, args)
	if err != nil {
		return err
	}

	if len(pos) != 0 {
		fs.Usage()
		return errUsage
	}

	p, err := c.findProject()
	if err != nil {
		return err
	}

	table, raw, err := loadRoutes(p, c.Stderr)
	if err != nil {
		return err
	}

	if *asJSON {
		_, err := c.Stdout.Write(raw)
		return err
	}

	fmt.Fprintf(c.Stdout, "global middleware: %s\n\n", strings.Join(table.Middleware, " → "))
	tw := tabwriter.NewWriter(c.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "METHOD\tPATH\tKIND\tAPI\tMIDDLEWARE\tHANDLER")
	for _, r := range table.Routes {
		method, path, ok := strings.Cut(r.Pattern, " ")
		if !ok {
			method, path = "*", r.Pattern
		}

		api := ""
		if r.API {
			api = "yes"
		}

		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", method, path, r.Kind, api, strings.Join(r.Middleware, " → "), r.Handler)
	}

	return tw.Flush()
}

// loadRoutes runs the app's routes command with .env and APP_DEV=1.
func loadRoutes(p *project.Project, stderr io.Writer) (*RouteTable, []byte, error) {
	env, err := project.LoadDotEnv(filepath.Join(p.Root, ".env"))
	if err != nil {
		return nil, nil, err
	}

	env["APP_DEV"] = "1"
	env["GOWORK"] = "off"

	var out bytes.Buffer
	cmd := exec.Command("go", "run", ".", "routes", "--json")
	cmd.Dir = p.Root
	cmd.Env = project.Environ(env)
	cmd.Stdout = &out
	cmd.Stderr = stderr

	if err := cmd.Run(); err != nil {
		return nil, nil, fmt.Errorf("running the app's routes command: %w", err)
	}

	var t RouteTable
	if err := json.Unmarshal(out.Bytes(), &t); err != nil {
		return nil, nil, fmt.Errorf("the app's routes command printed invalid JSON: %w", err)
	}

	return &t, out.Bytes(), nil
}

func (c *ctx) build(args []string) error {
	fs := c.flagSet("build", "[flags]",
		"Build a static (CGO_ENABLED=0), trimmed binary with the version stamped into main.version.")
	targets := fs.String("target", "", "comma separated os/arch targets, e.g. linux/amd64,linux/arm64 (default: host)")
	version := fs.String("version", "", "version to stamp (default: git describe, else dev)")
	output := fs.String("o", "dist", "output directory")
	deploy := fs.Bool("deploy", false, "also write a systemd unit, NGINX config and deploy notes to <o>/deploy")
	webGroup := fs.String("web-group", "www-data", "group the web server runs as (systemd unit, socket access)")
	domain := fs.String("domain", "example.com", "server_name for the NGINX config")

	pos, _, err := parse(fs, args)
	if err != nil {
		return err
	}

	if len(pos) != 0 {
		fs.Usage()
		return errUsage
	}

	p, err := c.findProject()
	if err != nil {
		return err
	}

	var ts []string
	for t := range strings.SplitSeq(*targets, ",") {
		if t = strings.TrimSpace(t); t != "" {
			ts = append(ts, t)
		}
	}

	return build.Run(build.Options{
		Project:  p,
		Targets:  ts,
		Version:  *version,
		Output:   *output,
		Deploy:   *deploy,
		WebGroup: *webGroup,
		Domain:   *domain,
		Stdout:   c.Stdout,
		Stderr:   c.Stderr,
	})
}
