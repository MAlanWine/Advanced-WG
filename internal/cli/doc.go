package cli

// JSON output of the command line (--json)
//
// The shapes below are stable: fields may be added, but existing fields keep
// their names and meaning. Times are RFC 3339; fields marked "omitted if
// empty" are left out when they have their zero value. Output never contains
// WireGuard private keys, preshared keys, TLS private keys, REALITY private
// keys or client access tokens (only `server show` prints the server's own
// access token, which clients need to join). Server inbound credentials
// (UUID, password, Shadowsocks key, REALITY private key) are never shown
// either. Errors are not JSON: they are
// written to stderr as "error: <message>" and reported through the exit code.
//
// Status (instance runtime status; "status" in the shapes below):
//
//	{"running": bool, "busy": bool, "since": time (omitted if empty),
//	 "has_xray": bool, "xray_running": bool,
//	 "desired_generation": int, "applied_generation": int, "in_sync": bool,
//	 "apply_method": "start"|"hot"|"restart"|"none" (omitted if empty),
//	 "last_error": string (omitted if empty), "applied_at": time (omitted if empty)}
//
// Instance (`instance list`, `instance status`; `server show` / `client show`
// add "server" / "client"):
//
//	{"id", "name", "kind": "server"|"client", "interface", "auto_start": bool,
//	 "status": Status, "server": Server (show only), "client": Client (show only)}
//
// Server:
//
//	{"api_port", "wg_port", "subnet", "mtu", "public_key", "token", "fingerprint",
//	 "xray": {"enabled": bool, "port", "security": "reality"|"none"|"tls", "reality_dest",
//	          "reality_sni", "reality_public_key", "reality_short_id",
//	          "inbound": CopiedInbound} (all but "enabled" omitted if empty; the
//	          reality_* fields describe the automatic inbound and are omitted
//	          when the server uses a copied inbound),
//	 "peers": int (number of registered clients),
//	 "firewall_ports": [{"port", "protocol": "tcp"|"udp", "purpose": "service"|"wireguard"|"xray"}],
//	 "join_url_template": "advwg://<token>@<public-address>:<api_port>?fp=<sha256>"}
//
// CopiedInbound (a server inbound library entry copied into the server;
// omitted while the server uses the automatic VLESS + REALITY inbound):
//
//	{"protocol": "vless"|"vmess"|"trojan"|"shadowsocks",
//	 "network": "tcp"|"ws"|"httpupgrade"|"xhttp"|"grpc", "security": "none"|"tls"|"reality",
//	 "method", "path", "host", "sni", "cert_file", "key_file", "pin_cert": bool,
//	 "reality_dest", "reality_server_names", "reality_public_key", "reality_short_id",
//	 "connect_address", "connect_port", "copied_from"}   (optional fields omitted if empty)
//
// Client:
//
//	{"server_host", "api_port", "fingerprint" (omitted if empty), "has_token": bool,
//	 "mode": "direct"|"xray", "local_port", "chain": [{"id", "name"}], "public_key",
//	 "fetched": bool, "address": "10.66.0.2/24" (omitted until fetched),
//	 "received": {"address", "server_ip", "subnet", "server_public_key", "wg_port",
//	              "mtu", "keepalive", "xray": {"port", "protocol", "security", "sni",
//	              "network", "connect_address", "connect_port"} (omitted if the server
//	              has no Xray; sni, network and connect_* omitted if empty),
//	              "fetched_at"} (omitted until fetched)}
//
// Apply (how a change reached a running instance; null/omitted when the
// service is not running and state.json was edited directly):
//
//	{"instance": name, "running": bool, "waited": bool (false with --no-wait or
//	 on timeout), "in_sync": bool, "desired_generation", "applied_generation",
//	 "apply_method" (omitted if empty), "last_error" (omitted if empty)}
//
// Mutation (`server create|set`, `client create|set|fetch`, `instance enable|disable`):
//
//	{"instance": Instance (with "server"/"client" details),
//	 "created": bool (create only; false when --if-not-exists found it),
//	 "fetch": {"message", "address", "pinned": bool, "fingerprint"} (fetch only),
//	 "apply": Apply (omitted if not applicable),
//	 "warnings": [string] (omitted if none; `server set` adds a note when
//	              the clients must fetch their config again)}
//
// Action (`instance start|stop|restart|delete`, `node delete`, `inbound delete`):
//
//	{"action": "start"|"stop"|"restart"|"delete", "kind": "server"|"client"|"node"|"inbound",
//	 "id", "name", "status": Status (start/stop/restart only)}
//
// `server join-url --json`: {"url", "host", "port", "fingerprint"}
// `server token --json`:    {"token", "regenerated": bool}
// `server peers --json`:
//
//	{"instance": name, "running": bool, "peers": [{"name", "ip", "public_key",
//	 "remote_addr", "created_at", "last_seen", "endpoint", "latest_handshake",
//	 "rx_bytes", "tx_bytes"}]}   (remote_addr, times and endpoint omitted if empty)
//
// `server remove-peer --json`: {"removed": Peer (as in peers), "apply": Apply}
//
// Node (`node list` = [Node], `node show`, `node add`):
//
//	{"id", "name", "protocol", "address", "port", "username", "method", "alter_id",
//	 "flow", "network", "security", "sni", "alpn", "fingerprint", "public_key",
//	 "short_id", "spider_x", "path", "host", "allow_insecure",
//	 "has_credentials": bool}   (optional fields omitted if empty; the UUID and
//	                             password are never shown: use `node link`)
//
// `node import --json`: {"added": [Node], "errors": [string]}
// `node set --json`:    {"node": Node, "apply": [Apply] (running clients using the node)}
// `node link --json`:   {"id", "name", "link"}
// `node test --json`:   {"id", "name", "ok": bool, "latency_ms": float, "error": string}
//
// Inbound (`inbound list` = [Inbound], `inbound show`):
//
//	{"id", "name", "protocol": "vless"|"vmess"|"trojan"|"shadowsocks", "port" (0 =
//	 the server's Xray port, omitted), "method", "network", "path", "host",
//	 "security": "none"|"tls"|"reality", "cert_file", "key_file", "alpn",
//	 "pin_cert": bool, "reality_public_key", "reality_dest", "reality_server_names",
//	 "reality_short_id", "connect_address", "connect_port", "sni", "fingerprint",
//	 "has_credentials": bool}   (optional fields omitted if empty; the UUID,
//	                             password/key and REALITY private key are never shown)
//
// `inbound add|set --json`:
//
//	{"inbound": Inbound, "warnings": [string] (e.g. a certificate file that cannot
//	 be read), "copied_by": [server name] (set only: servers holding an earlier
//	 copy, which they keep; omitted if none)}
//
// `settings show|set --json`:
//
//	{"xray_path", "wg_quick_path", "wg_path", "xray_log_level", "language"}
//	(empty paths mean auto-detect)
//
// `apply --json`:
//
//	{"dry_run": bool, "changes": [{"action": "create"|"update"|"delete"|"fetch",
//	 "kind": "server"|"client"|"node"|"inbound"|"settings", "name", "fields": [yaml field
//	 names] (omitted if none)}], "warnings": [string], "apply": [Apply] (running
//	 instances, omitted if none)}
//
// `export --json`: the network.yaml document as JSON (same field names).
//
// `service status --json`:
//
//	{"installed": bool, "running": bool, "detail" (omitted if empty), "endpoint",
//	 "reachable": bool, "access": "ok"|"denied"|"unavailable", "version",
//	 "data_dir" (both omitted unless access is ok), "running_instances": int}
//
// `version --json`: {"version", "os", "arch"}
