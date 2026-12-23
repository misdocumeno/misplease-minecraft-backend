# gate

Always-on front door for Velocity. It answers server-list pings itself (Java TCP
and Bedrock/RakNet UDP) while the proxy is frozen, and wakes/holds real
connections before splicing them to Velocity.

- Java: `25565/tcp` -> `velocity:25577`. Status pings are terminated by the gate
  from the cached `misplease:proxy:status` blob (online patched to 0 while
  asleep). Logins (next-state 2/3) refresh the hibernate state, request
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

The compose service publishes loopback `25566`, `19134` and `19133` during the
alongside rollout; the cutover commit gives it the public ports and removes them
from Velocity.
