#!/usr/bin/env python3
"""Daily stable-update resolver for Velocity, ViaVersion/ViaBackwards and the gate cap.

Runs on a GitHub-hosted runner (see .github/workflows/auto-update.yml). It only
edits tracked files; the workflow commits and pushes when `git status` shows a
diff, which lets `images` build + smoke gate the deploy like any other commit.

Protocol-gated: the effective max protocol is min(Velocity declared max,
ViaBackwards declared max). If it is already covered by the gate cap, the whole
run is a no-op even when newer Velocity/Via* releases exist. Only a higher
effective protocol triggers updates, or a retry when the latest `images` run on
the persistent auto-update branch failed and a newer stable release has appeared.
If the branch already contains the same targets (pending/failed PR, no newer
release), the run is also a no-op:

- Gate cap: highest stable Minecraft protocol in the latest ViaBackwards release's
  game_versions (PrismarineJS protocolVersions.json) -> max-protocol in
  infra/gate/status.toml. Only ever moves up.
- Velocity: latest stable GitHub release of PaperMC/Velocity -> server.version in
  infra/velocity/plugins.yml, then re-lock `velocity`. Its declared max protocol is
  read from ProtocolVersion.java at the release tag, so a ViaBackwards-only bump
  waits for Velocity support.
- ViaVersion / ViaBackwards: latest `release` on Modrinth -> re-lock both in
  main and tech lock files (they are unpinned in plugins.yml).
"""

from __future__ import annotations

import json
import os
import re
import subprocess
import sys
import time
import urllib.error
import urllib.request
from datetime import datetime
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
PLUGIN_LOCK_DIR = ROOT / "tools" / "plugin-lock"
VELOCITY_DESIRED = ROOT / "infra" / "velocity" / "plugins.yml"
VELOCITY_LOCK = ROOT / "infra" / "velocity" / "plugins-lock.yml"
MAIN_LOCK = ROOT / "infra" / "minecraft" / "main" / "plugins-lock.yml"
TECH_LOCK = ROOT / "infra" / "minecraft" / "tech" / "plugins-lock.yml"
GATE_STATUS = ROOT / "infra" / "gate" / "status.toml"

VIAVERSION_PROJECT = "P1OZGk5p"
VIABACKWARDS_PROJECT = "NpvuJQoq"
PROTOCOL_VERSIONS_URL = (
    "https://raw.githubusercontent.com/PrismarineJS/minecraft-data/master/"
    "data/pc/common/protocolVersions.json"
)


def log(message: str) -> None:
    print(message, flush=True)


def http_bytes(url: str, token: str | None = None, accept: str = "application/json") -> bytes:
    headers = {"User-Agent": "misplease-auto-update/1.0", "Accept": accept}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    last_error: Exception | None = None
    for attempt in range(3):
        try:
            request = urllib.request.Request(url, headers=headers)
            with urllib.request.urlopen(request, timeout=30) as response:
                return response.read()
        except urllib.error.HTTPError as error:
            if error.code < 500 and error.code != 429:
                raise
            last_error = error
        except (urllib.error.URLError, TimeoutError, OSError) as error:
            last_error = error
        if attempt < 2:
            time.sleep(2 * (attempt + 1))
    assert last_error is not None
    raise last_error


def http_json(url: str, token: str | None = None) -> object:
    return json.loads(http_bytes(url, token))


def http_text(url: str, token: str | None = None) -> str:
    return http_bytes(url, token, accept="text/plain").decode("utf-8")


def latest_velocity(token: str | None) -> str:
    release = http_json("https://api.github.com/repos/PaperMC/Velocity/releases/latest", token)
    assert isinstance(release, dict)
    if release.get("draft") or release.get("prerelease"):
        raise RuntimeError(f"Velocity latest release is not stable: {release.get('tag_name')}")
    tag = str(release.get("tag_name", "")).strip()
    version = tag[1:] if tag.lower().startswith("v") else tag
    if not re.fullmatch(r"\d+\.\d+\.\d+", version):
        raise RuntimeError(f"unexpected Velocity release tag: {tag!r}")
    return version


def latest_modrinth_release(project_id: str) -> dict:
    versions = http_json(f"https://api.modrinth.com/v2/project/{project_id}/version")
    assert isinstance(versions, list)
    releases = [v for v in versions if v.get("version_type") == "release"]
    if not releases:
        raise RuntimeError(f"no stable Modrinth release for project {project_id}")
    releases.sort(key=lambda v: datetime.fromisoformat(str(v["date_published"]).replace("Z", "+00:00")), reverse=True)
    return releases[0]


def max_protocol_for(game_versions: list[str]) -> int | None:
    entries = http_json(PROTOCOL_VERSIONS_URL)
    assert isinstance(entries, list)
    wanted = {str(v) for v in game_versions}
    protocols = [
        int(entry["version"])
        for entry in entries
        if entry.get("releaseType") == "release" and str(entry.get("minecraftVersion")) in wanted
    ]
    return max(protocols) if protocols else None


def parse_velocity_max_protocol(source: str) -> int:
    """Highest stable protocol declared in Velocity's ProtocolVersion enum."""
    protocols = []
    for match in re.finditer(
        r'^\s*(MINECRAFT_[A-Z0-9_]+)\((\d+)\s*,\s*"([^"]+)"',
        source,
        re.MULTILINE,
    ):
        constant, protocol, version = match.group(1), int(match.group(2)), match.group(3)
        if "SNAPSHOT" in constant.upper() or "snapshot" in version.lower():
            continue
        protocols.append(protocol)
    if not protocols:
        raise RuntimeError("no stable Minecraft protocol found in Velocity ProtocolVersion.java")
    return max(protocols)


def velocity_max_protocol(version: str, token: str | None = None) -> int:
    tag = f"v{version}"
    url = (
        f"https://raw.githubusercontent.com/PaperMC/Velocity/{tag}/"
        "api/src/main/java/com/velocitypowered/api/network/ProtocolVersion.java"
    )
    return parse_velocity_max_protocol(http_text(url, token))


def is_failed_auto_update_run(runs: list[dict]) -> bool:
    """Latest completed push/images run on main failed on a chore(auto-update) commit."""
    for run in runs:
        if run.get("status") != "completed":
            continue
        message = str((run.get("head_commit") or {}).get("message") or run.get("display_title") or "")
        return run.get("conclusion") == "failure" and message.startswith("chore(auto-update)")
    return False


def images_branch_failed(branch: str, token: str | None = None) -> bool:
    repo = os.environ.get("GITHUB_REPOSITORY") or "misdocumeno/misplease-minecraft-backend"
    url = (
        f"https://api.github.com/repos/{repo}/actions/workflows/images.yml/runs"
        f"?branch={branch}&event=push&per_page=5"
    )
    try:
        data = http_json(url, token)
        assert isinstance(data, dict)
        runs = data.get("workflow_runs", [])
        return is_failed_auto_update_run(runs if isinstance(runs, list) else [])
    except Exception as error:  # noqa: BLE001 - retry hint must not break the daily run
        log(f"could not check previous images runs on {branch}: {error}")
        return False


def images_auto_update_failed(token: str | None = None) -> bool:
    return images_branch_failed("auto-update", token) or images_branch_failed("main", token)


def remote_text(url: str, token: str | None = None) -> str | None:
    try:
        return http_text(url, token)
    except urllib.error.HTTPError as error:
        if error.code == 404:
            return None
        raise


def auto_update_branch_has_target(
    token: str | None,
    velocity_version: str,
    viaversion_version: str,
    viabackwards_version: str,
    protocol: int,
) -> bool:
    """True when the persistent auto-update branch already proposes these exact targets."""
    repo = os.environ.get("GITHUB_REPOSITORY") or "misdocumeno/misplease-minecraft-backend"
    base = f"https://raw.githubusercontent.com/{repo}/auto-update/"

    desired = remote_text(base + "infra/velocity/plugins.yml", token)
    if desired is None or parse_desired_velocity_version(desired) != velocity_version:
        return False
    gate = remote_text(base + "infra/gate/status.toml", token)
    if gate is None or parse_gate_max_protocol(gate) != protocol:
        return False
    for lock_path in (
        "infra/minecraft/main/plugins-lock.yml",
        "infra/minecraft/tech/plugins-lock.yml",
    ):
        lock = remote_text(base + lock_path, token)
        if lock is None:
            return False
        versions = parse_lock_versions(lock)
        if (
            versions.get("ViaVersion") != viaversion_version
            or versions.get("ViaBackwards") != viabackwards_version
        ):
            return False
    return True


def read_text(path: Path) -> str:
    with open(path, encoding="utf-8", newline="") as handle:
        return handle.read()


def write_text(path: Path, text: str) -> None:
    with open(path, "w", encoding="utf-8", newline="") as handle:
        handle.write(text)


def parse_desired_velocity_version(text: str) -> str | None:
    in_server = False
    for line in text.splitlines():
        if line.startswith("server:"):
            in_server = True
            continue
        if in_server and line and not line.startswith(" "):
            break
        if in_server:
            match = re.match(r'^\s+version:\s*"?([^"#\s]+)"?', line)
            if match:
                return match.group(1)
    return None


def desired_velocity_version(path: Path) -> str | None:
    return parse_desired_velocity_version(read_text(path))


def set_velocity_desired(path: Path, version: str) -> bool:
    lines = read_text(path).splitlines(keepends=True)
    in_server = False
    for index, line in enumerate(lines):
        if line.startswith("server:"):
            in_server = True
            continue
        if in_server and line and not line.startswith(" "):
            break
        if in_server and re.match(r"^\s+version:", line):
            if desired_velocity_version(path) == version:
                return False
            newline = "\r\n" if line.endswith("\r\n") else "\n"
            lines[index] = f'  version: "{version}"{newline}'
            write_text(path, "".join(lines))
            return True
    raise RuntimeError(f"server.version not found in {path}")


def parse_lock_versions(text: str) -> dict[str, str]:
    """Read server and plugin versions from a plugin-lock YAML file."""
    versions: dict[str, str] = {}
    section = None
    current: str | None = None
    for raw in text.splitlines():
        if raw.startswith("server:"):
            section = "server"
            current = None
            continue
        if raw.startswith("plugins:"):
            section = "plugins"
            current = None
            continue
        if section == "server" and re.match(r"^\s+name:", raw):
            current = "server"
        elif section == "plugins" and re.match(r"^\s+- name:", raw):
            current = raw.split("name:", 1)[1].strip().strip('"')
        if current and re.match(r"^\s+version:", raw):
            versions[current] = raw.split("version:", 1)[1].strip().strip('"')
    return versions


def lock_versions(path: Path) -> dict[str, str]:
    return parse_lock_versions(read_text(path))


def parse_gate_max_protocol(text: str) -> int | None:
    match = re.search(r"(?m)^\s*max-protocol\s*=\s*(\d+)", text)
    return int(match.group(1)) if match else None


def gate_max_protocol(path: Path) -> int | None:
    return parse_gate_max_protocol(read_text(path))


def set_gate_max_protocol(path: Path, protocol: int) -> bool:
    current = gate_max_protocol(path)
    if current is not None and protocol <= current:
        if protocol < current:
            log(f"gate max-protocol stays {current} (computed {protocol}; only moves up)")
        return False
    text = read_text(path)
    new_text, count = re.subn(r"(?m)^(\s*max-protocol\s*=\s*)\d+", rf"\g<1>{protocol}", text)
    if count != 1:
        raise RuntimeError(f"max-protocol not found in {path}")
    write_text(path, new_text)
    return True


def run_plugin_lock(desired: Path, lock: Path, only: list[str], token: str | None) -> None:
    command = [
        "node",
        "--experimental-strip-types",
        "src/cli.ts",
        "update",
        "--desired",
        str(desired),
        "--lock",
        str(lock),
    ]
    for name in only:
        command.extend(["--only", name])
    env = os.environ.copy()
    if token:
        env["GITHUB_TOKEN"] = token
    log(f"+ {' '.join(command)}")
    subprocess.run(command, cwd=PLUGIN_LOCK_DIR, env=env, check=True)


def set_output(key: str, value: str) -> None:
    output = os.environ.get("GITHUB_OUTPUT")
    if output:
        with open(output, "a", encoding="utf-8") as handle:
            handle.write(f"{key}={value}\n")


def main() -> int:
    token = os.environ.get("GITHUB_TOKEN") or None

    velocity_latest = latest_velocity(token)
    viaversion = latest_modrinth_release(VIAVERSION_PROJECT)
    viabackwards = latest_modrinth_release(VIABACKWARDS_PROJECT)
    viaversion_version = str(viaversion["version_number"])
    viabackwards_version = str(viabackwards["version_number"])
    via_protocol = max_protocol_for([str(v) for v in viabackwards.get("game_versions", [])])
    velocity_protocol = velocity_max_protocol(velocity_latest, token) if via_protocol is not None else None
    protocol = (
        min(via_protocol, velocity_protocol)
        if via_protocol is not None and velocity_protocol is not None
        else None
    )
    current_protocol = gate_max_protocol(GATE_STATUS)
    log(
        f"latest stable: Velocity {velocity_latest} (protocol {velocity_protocol}), "
        f"ViaVersion {viaversion_version}, ViaBackwards {viabackwards_version} "
        f"(protocol {via_protocol}), effective protocol {protocol}, gate cap {current_protocol}"
    )

    # Protocol-gated: routine stable bumps of Velocity/Via* with no new Minecraft
    # protocol are skipped on purpose to keep deploy risk near zero. If the latest
    # images run on an auto-update commit failed, allow a retry once newer stable
    # releases appear.
    if protocol is None:
        log("no common stable protocol declared by Velocity and ViaBackwards; no-op")
        set_output("summary", "")
        return 0
    retry_after_failure = images_auto_update_failed(token)
    if current_protocol is not None and protocol <= current_protocol and not retry_after_failure:
        log(f"latest stable protocol {protocol} is already covered by gate cap {current_protocol}; no-op")
        set_output("summary", "")
        return 0
    if auto_update_branch_has_target(
        token, velocity_latest, viaversion_version, viabackwards_version, protocol
    ):
        log("auto-update branch already contains the latest stable targets; no-op")
        set_output("summary", "")
        return 0
    if protocol <= (current_protocol or 0):
        log("previous auto-update images run failed; retrying with newer stable releases if any")

    changes: list[str] = []

    if desired_velocity_version(VELOCITY_DESIRED) != velocity_latest:
        set_velocity_desired(VELOCITY_DESIRED, velocity_latest)
        run_plugin_lock(VELOCITY_DESIRED, VELOCITY_LOCK, ["velocity"], token)
        changes.append(f"velocity {velocity_latest}")
    else:
        log(f"velocity already at {velocity_latest}")

    for label, lock_path in (("main", MAIN_LOCK), ("tech", TECH_LOCK)):
        versions = lock_versions(lock_path)
        current_via = versions.get("ViaVersion")
        current_backwards = versions.get("ViaBackwards")
        if current_via != viaversion_version or current_backwards != viabackwards_version:
            log(
                f"{label} Via* {current_via}/{current_backwards} -> "
                f"{viaversion_version}/{viabackwards_version}"
            )
            run_plugin_lock(
                ROOT / "infra" / "minecraft" / label / "plugins.yml",
                lock_path,
                ["ViaVersion", "ViaBackwards"],
                token,
            )
            changes.append(f"via {viaversion_version}/{viabackwards_version}")
        else:
            log(f"{label} Via* already at {viaversion_version}/{viabackwards_version}")

    if set_gate_max_protocol(GATE_STATUS, protocol):
        log(f"gate max-protocol -> {protocol}")
        changes.append(f"gate {protocol}")
    else:
        log(f"gate max-protocol already {current_protocol}")

    # De-duplicate while preserving order (main and tech share the via summary).
    summary_parts = list(dict.fromkeys(changes))
    summary = ", ".join(summary_parts)
    set_output("summary", summary)
    if summary:
        log(f"changes: {summary}")
    else:
        log("everything already up to date")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except Exception as error:  # noqa: BLE001 - surface a clear workflow failure
        print(f"auto-update failed: {error}", file=sys.stderr)
        sys.exit(1)
