# gate

Always-on front door for Velocity. It answers server-list pings itself (Java TCP
and Bedrock/RakNet UDP) while the proxy is frozen, and wakes/holds real
connections before splicing them to Velocity.

- Java: `25565/tcp` -> `velocity:25577`. While the proxy is awake, status
  pings are fetched live from Velocity with the client's own handshake, so
  Velocity echoes the matching protocol and renders the MOTD/maintenance
  itself. While asleep, the gate builds the status from `velocity.toml`
  (`motd`, `show-max-players`; mounted at `/config/velocity.toml:ro`), the
  `misplease:maintenance` flag and the client's protocol (capped by
  `max-protocol` in the tracked `infra/gate/status.toml`, mounted read-only at
  `/config/gate-status.toml`; currently 779 for Velocity 4.4.1 / 26.4.1); only
  stable extras (version name, favicon,
  modinfo) come from the cached `misplease:proxy:status` blob. Logins
  (next-state 2/3) are denied at the gate while maintenance is on without
  waking anything; otherwise they refresh the hibernate state, request
  `misplease:hibernate:wake:velocity` if needed, wait for a real status
  handshake, then splice. A wake timeout sends a Spanish login disconnect.
- Bedrock: `19132/tcp` + `19132/udp` -> `velocity:19132`. Geyser 2.12+ defaults
  to NetherNet (TCP signaling + UDP play), so TCP waits for first bytes, wakes
  the proxy, then splices. UDP forwards through per-client sessions; RakNet
  unconnected pings (0x01 + magic) are still answered from
  `misplease:proxy:raknet:status` while asleep, and other UDP packets queue
  briefly and flush after the same wake path.
- `:9101` serves `/healthz` and Prometheus `/metrics` (scraped by vmagent).

Environment overrides live in `config.go` (`GATE_*`); defaults match the
compose service names and the Redis keys used by `tools/hibernate`. Wake
coalescing and timeouts are documented in `.local/notes/proxy-hibernate-gate.md`.

Tests: `cd services/gate && go test ./...` (no external dependencies).
Image: `services/gate/Dockerfile` (multi-stage, scratch, non-root, read-only).

Prod publishes `25565/19132` on the gate only; Velocity has no public ports
(gate forwards to `velocity:25577` and `velocity:19132`).
