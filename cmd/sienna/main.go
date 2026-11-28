// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

// Command sienna scaffolds and manages sienna applications.
//
//	go install github.com/dusnm/sienna/cmd/sienna@latest
//	sienna init example.com/myapp
//	cd myapp && sienna dev
package main

import (
	"os"

	"github.com/dusnm/sienna/cmd/sienna/internal/cli"
)

// version can be set at build time with -ldflags "-X main.version=vX.Y.Z".
// When empty, the module version recorded by `go install` is used.
var version string

func main() {
	os.Exit(cli.Run(os.Args[1:], cli.IO{
		Stdin:   os.Stdin,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		Version: version,
	}))
}
