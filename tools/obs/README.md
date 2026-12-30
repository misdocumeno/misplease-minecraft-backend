# Observability (Victoria stack)

Lightweight metrics + logs + traces for the misplease stack. Deliberately **not**
LGTM: the game VM runs with a few hundred MiB of RAM to spare, so
Prometheus/Loki/Tempo would push it into swap.

| Piece | Role | Always on? |
|---|---|---|
| `victoriametrics` | metrics store, 48 h | yes |
| `victoria-traces` | OTLP traces store, 14 d | yes (idle until instrumented) |
| `victoria-logs` | logs store, 7 d | yes |
| `fluent-bit` | container logs -> VictoriaLogs | yes (~4 MB) |
| `vmagent` | scrapes node-exporter + cAdvisor + gate + hibernate -> VictoriaMetrics | yes (~5 MB) |
| `node-exporter` | host metrics | yes (~2 MB) |
| `cadvisor` | per-container metrics | yes (~12 MB) |
| `vtagent` | OTLP/gRPC trace receiver -> VictoriaTraces | yes (~3 MB) |
| `grafana` | dashboards, LAN `:3001` | on demand (`ui`) |

Measured on prod: core ~ 125 MB (~100 MB stores + ~27 MB agents). Agents are
split per signal because a single Alloy doing logs+metrics+traces measured
150 MB. Grafana adds ~170 MB. Every container has a hard `mem_limit`, so a
runaway scraper or UI cannot take the game down with it.

**Shipping:** a push touching `docker-compose.obs.yml` or `tools/obs/**` pins the
deploy, and the deployer applies this project only (`up -d`, core services) - no
maintenance mode, no empty gate, no game restart. Mixed commits do both.

Grafana is on demand on purpose: 170 MB resident is not free on a VM that already
swaps, and it holds no data of its own - starting it takes seconds.

## Use

Everything runs as its own Compose project (`misplease-obs`), so the deployer
never touches it and it never restarts the game.

```bash
cd /home/mis/misplease

# core (metrics + traces + logs), survives reboots
docker compose -f docker-compose.obs.yml up -d

# + Grafana (UI)
docker compose -f docker-compose.obs.yml --profile ui up -d

# drop the UI again (its data is kept). Use `stop`, not `down`: `down` takes the
# whole project, logs included.
docker compose -f docker-compose.obs.yml stop grafana
```

Grafana: `http://<prod-vm>:3001` (admin / `GRAFANA_ADMIN_PASSWORD` from the
stack `.env`). Nothing is published beyond the host; metrics, traces and logs
listen on `127.0.0.1` (`8428`, `10428`, `9428`).

## Logs ship live

`fluent-bit` tails Docker's json log files (`/var/lib/docker/containers/*/*-json.log`)
and pushes to VictoriaLogs' JSON endpoint as lines are written. That means:

- history survives a deploy, a container recreate, or `docker rm`;
- the only copy Docker keeps is a rotated buffer (`25m x 2` per container, set in
  `docker-compose.prod.yml`), so a chatty container cannot fill the disk;
- Fluent Bit persists read positions in `/fluent-bit/db`, so restarting it
  resumes instead of skipping the gap.

The json log path only carries the container id, so
`tools/obs/fluent-bit/container_name.lua` reads
`/var/lib/docker/containers/<id>/config.v2.json` once per id to restore
`container`, `service` and `image`. JSON log lines (auth) are unpacked into
fields; plain lines (Paper, Velocity, Postgres) become `_msg` verbatim.

Fields per entry: `container` (container name), `service` (compose service),
`image`, `stream` (`stdout`/`stderr`), `_msg`, `_time`. Query in Grafana, or with
LogsQL over HTTP:

```bash
curl -s 'http://127.0.0.1:9428/select/logsql/query' \
  --data-urlencode 'query=container:=misplease-main "logged in"' \
  --data-urlencode 'limit=50'
```

For a period before this was on (or if Fluent Bit was down long enough to rotate
the buffer away), backfill from what Docker still has:

```bash
python3 tools/obs/import-logs.py --since 48h
```

## Sending traces

`vtagent` listens on the `misplease_default` network at **`vtagent:4317`**
(OTLP over gRPC only; vtagent has no OTLP/HTTP listener). Use the OTLP/gRPC
exporter in the sender pointing at `http://vtagent:4317` (insecure inside the
compose network) and it forwards to VictoriaTraces'
`/insert/opentelemetry/v1/traces`.

VictoriaTraces stores them with 14 d retention and Grafana reaches it through the
Tempo API (`/select/tempo`), so TraceQL and Traces Drilldown both work.

## Adding a metric or a dashboard

- Log pipeline: `tools/obs/fluent-bit/`.
- Metric scraping: `tools/obs/vmagent/vmagent.yml` (cAdvisor/node-exporter flags
  live in `docker-compose.obs.yml`). Sources: node-exporter `:9100`, cAdvisor
  `:8080`, gate `misplease-gate:9101`, hibernate agent `misplease-hibernate:9102`.
- Datasources: `tools/obs/grafana/provisioning/datasources/datasources.yml`.
- Dashboards: `tools/obs/grafana/dashboards/*.json` (file provider, `misplease`
  folder). `misplease-host.json` is the RAM/CPU/disk one;
  `misplease-hibernate.json` covers hibernation and gate wake behaviour.

## Rules

- Change these files here and push; do not edit them on the VM.
- Do not add this stack to `docker-compose.prod.yml`: the deployer's
  `up --remove-orphans` would fight it.
- Keep the base image tags pinned (no `latest`).
