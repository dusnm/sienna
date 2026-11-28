// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package build

import (
	"strings"
	"testing"
)

func TestDeployFiles(t *testing.T) {
	files, err := DeployFiles(DeployData{Name: "demo", WebGroup: "http", Domain: "demo.example", Web: true})
	if err != nil {
		t.Fatal(err)
	}

	unit := string(files["demo.service"])
	for _, want := range []string{
		"ExecStart=/usr/local/bin/demo serve",
		"Group=http",
		"RuntimeDirectory=demo",
		"Environment=APP_SOCKET_PATH=/run/demo/demo.sock",
		"Environment=APP_REQUEST_ID_HEADER=X-Request-ID",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit missing %q", want)
		}
	}

	nginx := string(files["nginx.conf"])
	for _, want := range []string{
		"server unix:/run/demo/demo.sock;",
		"server_name demo.example;",
		"proxy_set_header X-Real-IP $remote_addr;",
		"proxy_set_header X-Request-ID $request_id;",
		"location = /login",
		"limit_req_zone",
	} {
		if !strings.Contains(nginx, want) {
			t.Errorf("nginx.conf missing %q", want)
		}
	}

	api, _ := DeployFiles(DeployData{Name: "svc", WebGroup: "www-data", Domain: "x", Web: false})
	if strings.Contains(string(api["nginx.conf"]), "/login") || strings.Contains(string(api["env.example"]), "SESSION") {
		t.Error("API-only deploy files mention web-only settings")
	}
}
