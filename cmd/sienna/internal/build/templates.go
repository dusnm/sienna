// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package build

const unitTmpl = `# Install as /etc/systemd/system/[[.Name]].service
[Unit]
Description=[[.Name]]
After=network.target

[Service]
Type=exec
ExecStart=/usr/local/bin/[[.Name]] serve
EnvironmentFile=/etc/[[.Name]]/env
Environment=APP_NETWORK=unix
Environment=APP_SOCKET_PATH=/run/[[.Name]]/[[.Name]].sock
Environment=APP_REQUEST_ID_HEADER=X-Request-ID

# A throwaway user, with the web server's group so NGINX can reach the
# socket (created 0660 inside a 0750 runtime directory).
DynamicUser=yes
Group=[[.WebGroup]]
RuntimeDirectory=[[.Name]]
RuntimeDirectoryMode=0750
UMask=0007
# Uncomment for persistent data in /var/lib/[[.Name]]:
# StateDirectory=[[.Name]]

# Graceful shutdown: the server drains in-flight requests on SIGTERM.
KillSignal=SIGTERM
TimeoutStopSec=20
Restart=on-failure
RestartSec=2

# Hardening.
NoNewPrivileges=yes
CapabilityBoundingSet=
AmbientCapabilities=
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
RestrictNamespaces=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
SystemCallArchitectures=native
SystemCallFilter=@system-service
# Deny other syscalls with EPERM instead of killing the process.
SystemCallErrorNumber=EPERM

[Install]
WantedBy=multi-user.target
`

const nginxTmpl = `# Include from the http {} block, e.g. /etc/nginx/conf.d/[[.Name]].conf
#
# Rate limiting lives here rather than in the app. Uncomment to enable:
# limit_req_zone $binary_remote_addr zone=[[.Name]]_general:10m rate=10r/s;
# limit_req_zone $binary_remote_addr zone=[[.Name]]_auth:10m rate=5r/m;

upstream [[.Name]] {
    server unix:/run/[[.Name]]/[[.Name]].sock;
    keepalive 16;
}

server {
    listen 80;
    listen [::]:80;
    server_name [[.Domain]];

    # TLS: run certbot --nginx (or add listen 443 ssl + certificates), then
    # enable HSTS in the app's SecureHeaders config.

    client_max_body_size 1m;

    proxy_http_version 1.1;
    proxy_set_header Connection "";
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Request-ID $request_id;
[[- if .Web]]

    location /assets/ {
        proxy_pass http://[[.Name]];
        expires 7d;
    }

    location = /login {
        # limit_req zone=[[.Name]]_auth burst=5 nodelay;
        proxy_pass http://[[.Name]];
    }
[[- end]]

    location / {
        # limit_req zone=[[.Name]]_general burst=20 nodelay;
        proxy_pass http://[[.Name]];
    }
}
`

const envTmpl = `# Install as /etc/[[.Name]]/env (mode 0640, root:root); systemd reads it
# before dropping privileges. Network settings are set by the unit.
APP_LOG_LEVEL=info
[[- if .Web]]
# head -c 32 /dev/urandom | base64
APP_SESSION_KEY=
[[- end]]
# Comma separated bearer tokens, 32+ characters each (API projects).
APP_API_TOKENS=
`

const readmeTmpl = `# Deploying [[.Name]]

1. Copy the binary:

       install -m 0755 [[.Name]]-linux-amd64 /usr/local/bin/[[.Name]]

2. Configure secrets:

       install -d -m 0750 /etc/[[.Name]]
       install -m 0640 env.example /etc/[[.Name]]/env   # then fill it in

3. Install and start the service:

       install -m 0644 [[.Name]].service /etc/systemd/system/
       systemctl daemon-reload
       systemctl enable --now [[.Name]]
       journalctl -u [[.Name]] -f   # application log (stderr) and audit log (stdout, JSON)

4. Configure NGINX (its worker user must be in the [[.WebGroup]] group; on
   Arch the web server group is usually http, on Debian www-data, set it with
   ` + "`sienna build --deploy --web-group <group>`" + `):

       install -m 0644 nginx.conf /etc/nginx/conf.d/[[.Name]].conf
       nginx -t && systemctl reload nginx

Over the unix socket every request is treated as coming from the proxy, so
APP_TRUSTED_PROXIES is not needed; the client IP comes from X-Real-IP and
the request ID from NGINX's $request_id.
`
