# plugin-lock

`plugins.yml` is the **desired** set (which plugin, which version). `plugins-lock.yml`
is the **resolved** set (exact file, URL, hash) that the image build bakes into a
server. Only the lock is consumed by CI/prod.

## CLI

```bash
cd tools/plugin-lock
node --experimental-strip-types src/cli.ts --help
```

- `update --desired <plugins.yml> --lock <plugins-lock.yml> [--only <name> ...] [--minecraft <version>]`
  resolves desired entries and writes the lock. `--only` refreshes just those
  entries (plugins or the server entry, e.g. `velocity`) and preserves the rest;
  `--minecraft` caps selection to jars that still support that server version.
- `download --lock <plugins-lock.yml> --out <dir> [--server-out <dir>]` fetches
  every pinned artifact.
- `-h`/`--help` prints the full reference (options, desired fields, sources).

## Adding a plugin

1. Add the entry to the right `plugins.yml`:
   - `infra/velocity/plugins.yml` for the proxy
   - `infra/minecraft/main/plugins.yml` for main
   - `infra/minecraft/tech/plugins.yml` for tech

   Prefer `source: modrinth` when the project exists there; Hangar/Spigot/GitHub
   are fallbacks. Pin `version:` only when you need to (a version line/build, or a
   known-good pin); otherwise omit it so the lock takes the newest release.

2. Resolve just that name (never the whole file, unless you intend to drift every
   other pin):

   ```bash
   cd tools/plugin-lock
   node --experimental-strip-types src/cli.ts update \
     --desired ../../infra/velocity/plugins.yml \
     --lock ../../infra/velocity/plugins-lock.yml \
     --only LimboAPI
   ```

   `--only` also works for a name that is not in the lock yet (first pin), and for
   changing a plugin's `source` (e.g. `spiget` → `modrinth`) without duplicating it.
   Pass `--only` once per name to update several.

3. Commit **both** files and push. The `images` workflow rebuilds only the cells
   whose `plugins-lock.yml` changed, then smoke boots them.

## Removing a plugin

Delete the entry from `plugins.yml` and run the same `update` command. The lock
row disappears; the next image no longer contains the jar. Runtime data under
`infra/**/data/` is untouched.
