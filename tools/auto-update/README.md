# auto-update

Daily GitHub-hosted job (`.github/workflows/auto-update.yml`) that bumps only
**stable** releases, and only when a new Minecraft protocol needs support:

- **Gate/trigger**: the effective max protocol is `min(Velocity declared max,
  ViaBackwards declared max)`:
  - ViaBackwards: highest stable Minecraft protocol in its latest Modrinth
    release's `game_versions`, using PrismarineJS `minecraft-data`
    `protocolVersions.json`.
  - Velocity: highest stable protocol in `ProtocolVersion.java` at the latest
    stable release tag.
  If that effective protocol is already covered by `max-protocol` in
  `infra/gate/status.toml`, the run is a **no-op** — newer Velocity/Via* patch
  releases are ignored on purpose. Only a higher effective protocol triggers an
  update. If the latest `images` run on an auto-update commit failed, a newer
  stable release is allowed to retry even at the same protocol.
- **On a new protocol**: bump the gate `max-protocol` (only moves up), and also
  update to latest stable:
  - **Velocity**: latest non-prerelease `PaperMC/Velocity` GitHub release ->
    `server.version` in `infra/velocity/plugins.yml`, then re-lock `velocity`.
  - **ViaVersion + ViaBackwards**: latest Modrinth `release` (never
    beta/snapshot) -> re-lock both names on `main` and `tech` (they are
    unpinned in `plugins.yml`; the locks hold the pins).

Branch/PR flow (no direct commits to `main`):

- Credentials are split: `PLUGIN_GITHUB_TOKEN` is a fine-grained PAT with
  Contents/PR write scoped to this repo only; `PLUGIN_REPOS_READ_TOKEN` is a
  Contents read-only PAT for the private plugin/fork repos used by
  `plugin-lock` (materialize and lock updates).
- If nothing changed, or the persistent `auto-update` branch already contains
  the same targets, the workflow makes no commit/push.
- Otherwise it force-resets the persistent `auto-update` branch from `main`,
  commits `chore(auto-update): ...`, force-pushes the branch with
  `PLUGIN_GITHUB_TOKEN`, and opens/updates a PR to `main`.
- A push to `auto-update` runs `images` for smoke only (no GHCR push, no deploy,
  no promote). No workflow triggers on `pull_request`.
- When branch smoke is green, `auto-update-merge` squash-merges the PR via the
  PAT; the resulting push to `main` runs normal `images` + `deploy`. A failed
  smoke leaves the PR/branch open and `auto-update-notify` opens/updates the
  "Auto-update failed" issue with the run link.
- Newer stable releases update the same branch/PR; without newer releases it is
  a no-op.

Not updated automatically: proxy plugins such as LimboAPI (pinned manually when
Velocity requires it) or server lines (Paper/Purpur 26.3).

Run locally without committing:

```bash
python tools/auto-update/update.py
```
