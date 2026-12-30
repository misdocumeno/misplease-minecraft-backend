"""Pure decisions of the hibernate agent.

No docker, no redis, no cgroups, no clock: `agent.py` passes the observed values
and executes the answer. Keeping the rules here means the state machine can be
tested on any machine (no root, no VM) while the privileged I/O stays in
`agent.py`.

Why this exists: on 2026-11-19 a deploy recreated the agent in the middle of a
freeze's reclaim ladder, leaving `main` frozen at 2.4 GiB. The durable state was
fine; the fast wake-poll loop simply never ran `tick()`, which is the step that
finishes an interrupted ladder. `tick_due()` makes that rule explicit.
"""

from __future__ import annotations

import re
from datetime import datetime, timezone
from urllib.parse import unquote, urlsplit

_MAINTENANCE_ENABLED = re.compile(r'"enabled"\s*:\s*(true|false)', re.IGNORECASE)


def maintenance_enabled(raw: str | None) -> bool:
    """Whether the Redis maintenance flag is on.

    Accepts the bare forms (`1`/`true`/`on`) and the JSON value the deployer
    writes (`{"enabled":true,...}`), matching VelocityMaintenancePlugin.
    """
    if not raw or not raw.strip():
        return False
    value = raw.strip().lower()
    if value in ("1", "true", "on"):
        return True
    if value in ("0", "false", "off"):
        return False
    match = _MAINTENANCE_ENABLED.search(raw)
    return bool(match and match.group(1).lower() == "true")


def redis_endpoint(url: str) -> tuple[str, int, str, str | None]:
    """Split a `redis://` URL into (host, port, db, password).

    Exists so the password can travel in `REDISCLI_AUTH` instead of argv: a
    `TimeoutExpired` repr includes the command line, which used to print the
    whole URL - credentials included - into the logs during a Redis bounce.
    """
    parts = urlsplit(url)
    return (
        parts.hostname or "localhost",
        parts.port or 6379,
        (parts.path or "/0").lstrip("/") or "0",
        unquote(parts.password) if parts.password else None,
    )


def server_is_empty(server: str, presence: dict | None) -> bool:
    """Whether one managed server has no players according to proxy presence.

    Backends are checked through the per-server counts. The proxy itself has no
    entry in `servers` (that map only lists backends with players), so it must
    use the overall count/empty flag or it would look empty while people are on
    main/tech.
    """
    if not presence:
        return False
    if server == "velocity":
        return presence.get("empty") is True and int(presence.get("count") or 0) == 0
    occupied = presence.get("servers") or {}
    return int(occupied.get(server, 0)) == 0


def presence_age_seconds(updated_at: str, now: datetime) -> float:
    """Seconds since the presence payload was last *changed*.

    `velocity-presence` writes RFC 3339 with nanoseconds (`...123456789Z`) and
    Go/Python clients may pad or omit the fraction. A parser that silently
    returns 0 on an odd shape would keep an empty backend awake forever, so the
    caller gets 0 only for genuinely unparseable input (and then seeds its idle
    timer from "now", which is the conservative direction).
    """
    try:
        text = updated_at.replace("Z", "+00:00")
        if "." in text:
            head, rest = text.split(".", 1)
            fraction = ""
            tz = "+00:00"
            for i, ch in enumerate(rest):
                if ch.isdigit():
                    fraction += ch
                else:
                    tz = rest[i:]
                    break
            text = f"{head}.{(fraction + '000000')[:6]}{tz}"
        then = datetime.fromisoformat(text)
    except Exception:
        return 0.0
    if then.tzinfo is None:
        then = then.replace(tzinfo=timezone.utc)
    return max(0.0, (now - then).total_seconds())


def freeze_blocker(
    *,
    deploy_pending: bool,
    maintenance_on: bool,
    backup_running: bool,
    wake_requested: bool,
    has_rcon_password: bool,
) -> str | None:
    """Why an empty server must stay awake, or None when it may freeze.

    Order matters only for the log line (first matching refusal wins).
    """
    if deploy_pending:
        return "deploy pending"
    if maintenance_on:
        return "maintenance on"
    if backup_running:
        return "backup running"
    if wake_requested:
        return "wake requested"
    if not has_rcon_password:
        return "no RCON password"
    return None


def should_reclaim(
    *,
    memory_bytes: int,
    floor_bytes: int,
    deploy_pending: bool,
    backup_running: bool,
) -> bool:
    """Finish a freeze whose reclaim ladder was interrupted (agent restart)."""
    if deploy_pending or backup_running:
        # A deploy unpauses it anyway; a backup is reading the server's files.
        return False
    return memory_bytes > floor_bytes


def tick_due(
    *,
    sleeping: bool,
    now: float,
    last_tick: float,
    poll_seconds: float,
) -> bool:
    """Whether the slow reconciler must run on this loop iteration.

    With nothing asleep the loop ticks every iteration. With everything asleep it
    polls wake keys once a second, but must still run the reconciler periodically
    (converge an interrupted freeze, adopt a container thawed outside the agent).
    """
    if not sleeping:
        return True
    return (now - last_tick) >= poll_seconds


def _escape_label(value: str) -> str:
    return str(value).replace("\\", "\\\\").replace('"', '\\"').replace("\n", "\\n")


def render_metrics(
    *,
    servers: list[str],
    asleep: dict[str, bool],
    memory_bytes: dict[str, int | None],
    freezes: dict[str, int],
    wakes: dict[str, int],
    dry_run: bool,
) -> str:
    """Render the hibernate agent's Prometheus text exposition.

    Pure so it can be tested without HTTP or cgroups. A missing memory reading is
    omitted rather than reported as 0: 0 bytes would look like a fully reclaimed
    server instead of a failed read.
    """
    lines: list[str] = []

    def emit(
        name: str,
        help_text: str,
        kind: str,
        samples: list[tuple[dict[str, str], int]],
    ) -> None:
        lines.append(f"# HELP {name} {help_text}")
        lines.append(f"# TYPE {name} {kind}")
        for labels, value in samples:
            labels_text = ""
            if labels:
                pairs = ",".join(f'{key}="{_escape_label(val)}"' for key, val in labels.items())
                labels_text = "{" + pairs + "}"
            lines.append(f"{name}{labels_text} {value}")

    emit(
        "hibernate_asleep",
        "Whether the managed server is currently frozen (1) or awake (0).",
        "gauge",
        [({"server": server}, 1 if asleep.get(server) else 0) for server in servers],
    )
    emit(
        "hibernate_memory_current_bytes",
        "cgroup v2 memory.current for the managed server.",
        "gauge",
        [
            ({"server": server}, memory_bytes[server])
            for server in servers
            if memory_bytes.get(server) is not None
        ],
    )
    emit(
        "hibernate_freezes_total",
        "Freeze operations completed by the agent since start.",
        "counter",
        [({"server": server}, freezes.get(server, 0)) for server in servers],
    )
    emit(
        "hibernate_wakes_total",
        "Thaw operations completed by the agent since start.",
        "counter",
        [({"server": server}, wakes.get(server, 0)) for server in servers],
    )
    emit(
        "hibernate_dry_run",
        "1 when HIBERNATE_DRY_RUN is enabled (freezes are only logged).",
        "gauge",
        [({}, 1 if dry_run else 0)],
    )
    return "\n".join(lines) + "\n"
