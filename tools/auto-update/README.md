# auto-update

Daily GitHub-hosted job (`.github/workflows/auto-update.yml`) that bumps only
**stable** releases, and only when a new Minecraft protocol needs support:

- **Gate/trigger**: highest stable Minecraft protocol in the latest ViaBackwards
  release's `game_versions`, using PrismarineJS `minecraft-data`
  `protocolVersions.json`. If that protocol is already covered by
  `max-protocol` in `infra/gate/status.toml`, the run is a **no-op** — newer
  Velocity/Via* patch releases are ignored on purpose. Only a higher protocol
  triggers an update.
- **On a new protocol**: bump the gate `max-protocol` (only moves up), and also
  update to latest stable:
  - **Velocity**: latest non-prerelease `PaperMC/Velocity` GitHub release ->
    `server.version` in `infra/velocity/plugins.yml`, then re-lock `velocity`.
  - **ViaVersion + ViaBackwards**: latest Modrinth `release` (never
    beta/snapshot) -> re-lock both names on `main` and `tech` (they are
    unpinned in `plugins.yml`; the locks hold the pins).

If nothing changed, it makes no commit. Otherwise the workflow commits to
`main` as `chore(auto-update): ...` and pushes with `PLUGIN_GITHUB_TOKEN` so
`images` (build + smoke) and `deploy` run normally. A failed smoke does not pin
`wanted`, so prod stays on the previous SHA; `auto-update-notify` opens/updates
the "Auto-update failed" issue with the run link.

Not updated automatically: proxy plugins such as LimboAPI (pinned manually when
Velocity requires it) or server lines (Paper/Purpur 26.3).

Run locally without committing:

```bash
python tools/auto-update/update.py
```
