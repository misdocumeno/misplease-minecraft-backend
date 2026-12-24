import { readFile, writeFile } from "node:fs/promises"
import { parseArgs } from "node:util"
import { parse, stringify } from "yaml"
import { readDesired } from "./desired.ts"
import { downloadArtifact } from "./download.ts"
import type { DesiredPlugin, LockFile, LockedArtifact } from "./model.ts"
import { compatibilityLine, lockArtifact } from "./resolve.ts"

function parseCli() {
  try {
    return parseArgs({
      args: process.argv.slice(2),
      options: {
        desired: { type: "string" },
        lock: { type: "string" },
        out: { type: "string" },
        "server-out": { type: "string" },
        only: { type: "string", multiple: true },
        minecraft: { type: "string" },
        help: { type: "boolean", short: "h" },
      },
      allowPositionals: true,
    })
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error)
    console.error(`plugin-lock: ${message}`)
    usage(2)
  }
}
const { positionals, values } = parseCli()

/** Sources that expose per-jar game versions so --minecraft can cap selection. */
const MINECRAFT_CEILING_SOURCES = new Set(["modrinth", "hangar", "papermc", "purpur"])

function usage(exitCode: 0 | 2 = 2): never {
  const print = exitCode === 0 ? console.log : console.error
  print(`plugin-lock — resolve desired plugins.yml files into pinned plugins-lock.yml files

Usage:
  plugin-lock update --desired <plugins.yml> --lock <plugins-lock.yml>
                     [--only <name> ...] [--minecraft <serverVersion>]
  plugin-lock download --lock <plugins-lock.yml> --out <dir> [--server-out <dir>]
  plugin-lock --help

Commands:
  update      Resolve desired entries to exact version + URL + hash and write the lock.
              Without --only, re-resolves entries whose desired pin changed or is absent
              and reuses unchanged pins. With --only, re-resolves just those names (plugin
              or server entry, e.g. velocity) and keeps every other lock row untouched.
              Pass --only once per name to update several.
  download    Download every pinned artifact into --out (the server jar into --server-out,
              or --out if omitted).

Options:
  --desired <path>    Desired plugins.yml to read (update).
  --lock <path>       Lock file to read/write (update, download).
  --out <dir>         Destination directory for plugin jars (download).
  --server-out <dir>  Destination directory for the server jar (download; default --out).
  --only <name>       Limit update to this entry; repeat for several names.
  --minecraft <ver>   Requires --only. Pick the newest jar whose declared game versions
                      include something <= <ver> (modrinth, hangar, papermc, purpur).
  -h, --help          Show this help and exit.

Desired file:
  Top-level server: and plugins: entries. Every entry needs name and source.
  Common fields: version, build, channel, jar (exact filename or /regex/), asset.
  Source fields: modrinth (id/slug, loaders), github (repo, version/tag), hangar (id),
  spiget (numeric id), papermc/purpur (version, build), git (repo, commit, jar, java,
  builder, task), jenkins (server, id, build, jar), geysermc (id, asset, version).
  Sources: modrinth, github, hangar, spiget, papermc, purpur, git, jenkins, geysermc.
  Omitting version takes the newest release (stable) build; set channel: beta/alpha
  explicitly to opt in. Lock rows always carry an exact version + hash; git sources
  pin the exact commit instead of a content hash.

Environment:
  GITHUB_TOKEN   Optional. Raises GitHub API limits and enables private repos.

Examples:
  cd tools/plugin-lock
  node --experimental-strip-types src/cli.ts update \\
    --desired ../../infra/velocity/plugins.yml \\
    --lock ../../infra/velocity/plugins-lock.yml --only LimboAPI
  node --experimental-strip-types src/cli.ts download \\
    --lock ../../infra/minecraft/main/plugins-lock.yml \\
    --out .materialize/main/jars --server-out .materialize/main/server`)
  process.exit(exitCode)
}

async function settle(entries: DesiredPlugin[]): Promise<{ locked: LockedArtifact[]; skipped: string[]; errors: string[] }> {
  const locked: LockedArtifact[] = []
  const skipped: string[] = []
  const errors: string[] = []
  async function one(entry: DesiredPlugin): Promise<void> {
    if (entry.source === "local") {
      skipped.push(entry.name)
      return
    }
    try {
      locked.push(await lockArtifact(entry))
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error)
      errors.push(`${entry.name}: ${message}`)
    }
  }
  const remote = entries.filter((entry) => entry.source !== "git")
  const git = entries.filter((entry) => entry.source === "git")
  await Promise.all(remote.map((entry) => one(entry)))
  for (const entry of git) await one(entry)
  return { locked, skipped, errors }
}

function inRequestOrder(entries: DesiredPlugin[], locked: LockedArtifact[]): LockedArtifact[] {
  return entries.flatMap((entry) => {
    const match = locked.find((artifact) => artifact.name === entry.name && artifact.source === entry.source)
    return match ? [match] : []
  })
}

function desiredVersion(entry: DesiredPlugin): string | undefined {
  return entry.version ?? entry.commit ?? entry.build
}

/** Keep an existing lock row when the desired pin is unchanged (avoids Spiget/etc rehits). */
function reusePinned(entry: DesiredPlugin, previous: LockFile): LockedArtifact | undefined {
  const version = desiredVersion(entry)
  if (!version) return undefined
  const artifacts = [...(previous.plugins ?? []), ...(previous.server ? [previous.server] : [])]
  return artifacts.find((artifact) => {
    if (artifact.name !== entry.name || artifact.source !== entry.source || artifact.version !== version) {
      return false
    }
    if (entry.source === "git") {
      // Commit is the pin; no content hash. jar/java/builder must still match desired.
      if (entry.id && artifact.url !== entry.id) return false
      if ((entry.jar ?? "") !== (artifact.jar ?? "")) return false
      if ((entry.java ?? "") !== (artifact.java ?? "")) return false
      return true
    }
    if (!artifact.sha256 && !artifact.sha512 && !artifact.sha1) return false
    return true
  })
}

function mergeOnly(previous: LockFile, refreshed: LockedArtifact[], serverName: string | undefined): LockFile {
  // Match by name so --only can migrate sources (e.g. modrinth → git) without duplicating rows.
  const byName = new Map(refreshed.map((artifact) => [artifact.name, artifact]))
  const replace = (artifact: LockedArtifact | undefined): LockedArtifact | undefined => {
    if (!artifact) return undefined
    return byName.get(artifact.name) ?? artifact
  }
  const plugins = (previous.plugins ?? []).map((artifact) => replace(artifact)!)
  // New names from --only that were not in the lock yet (first pin).
  for (const artifact of refreshed) {
    if (serverName && artifact.name === serverName) {
      continue
    }
    const exists = plugins.some((row) => row.name === artifact.name)
    if (!exists) plugins.push(artifact)
  }
  return {
    server: replace(previous.server),
    plugins,
  }
}

async function update(
  desiredPath: string,
  lockPath: string,
  onlyNames: string[],
  minecraftCeiling: string | undefined,
): Promise<number> {
  const desired = await readDesired(desiredPath)
  const server = desired.server
    ? { ...desired.server, name: desired.server.name || desired.server.id || desired.server.source }
    : undefined
  // Prefer server.version (Paper/Velocity line) for git bytecode/JVM hints; top-level minecraft is legacy alias.
  const serverMinecraft = server?.version ?? desired.minecraft
  const allEntries = [...(server ? [server] : []), ...desired.plugins].map((entry) =>
    entry.source === "git" ? { ...entry, serverMinecraft } : entry,
  )
  let previous: LockFile = { plugins: [] }
  try {
    previous = parse(await readFile(lockPath, "utf8")) as LockFile
  } catch {
    previous = { plugins: [] }
  }

  const only = onlyNames.map((name) => name.trim()).filter(Boolean)
  const ceiling = minecraftCeiling?.trim() || undefined
  if (ceiling && only.length === 0) {
    console.error("--minecraft requires --only (pass the server version as the ceiling, e.g. --minecraft 1.20.1)")
    return 1
  }
  if (only.length > 0) {
    const missing = only.filter((name) => !allEntries.some((entry) => entry.name === name))
    if (missing.length > 0) {
      for (const name of missing) console.error(`--only ${name}: not in ${desiredPath}`)
      return 1
    }
    if (!(previous.plugins?.length || previous.server)) {
      console.error(`--only needs an existing lock at ${lockPath}`)
      return 1
    }
  }

  const entries =
    only.length > 0 ? allEntries.filter((entry) => only.includes(entry.name)) : allEntries

  if (ceiling) {
    const unsupported = entries.filter((entry) => !MINECRAFT_CEILING_SOURCES.has(entry.source))
    if (unsupported.length > 0) {
      for (const entry of unsupported) {
        console.error(
          `--minecraft ${ceiling}: ${entry.name} source ${entry.source} has no per-jar Minecraft versions (use modrinth/hangar/papermc/purpur)`,
        )
      }
      return 1
    }
  }

  const toResolve = entries.map((entry) => (ceiling ? { ...entry, minecraftCeiling: ceiling } : entry))

  // With --only, always re-resolve those names (even if desired pins a version).
  const pending =
    only.length > 0 ? toResolve : toResolve.filter((entry) => !reusePinned(entry, previous))
  const reused =
    only.length > 0
      ? []
      : toResolve.flatMap((entry) => {
          const artifact = reusePinned(entry, previous)
          if (artifact) console.log(`reused ${artifact.name} ${artifact.version}`)
          return artifact ? [artifact] : []
        })
  const result = await settle(pending)
  result.locked.push(...reused)
  const ordered = inRequestOrder(entries, result.locked)
  const filenames = new Set<string>()
  for (const artifact of ordered) {
    if (filenames.has(artifact.filename)) {
      result.errors.push(`${artifact.name}: duplicate filename ${artifact.filename}`)
    }
    filenames.add(artifact.filename)
    console.log(compatibilityLine(serverMinecraft ?? desired.minecraft, artifact))
  }

  let lock: LockFile
  if (only.length > 0) {
    lock = mergeOnly(previous, ordered, server?.name)
  } else {
    // Keep previous rows for names that failed this run (private GH without token, etc.).
    // Never write a truncated lock that drops still-desired plugins.
    const previousByKey = new Map(
      [...(previous.plugins ?? []), ...(previous.server ? [previous.server] : [])].map((artifact) => [
        `${artifact.source}:${artifact.name}`,
        artifact,
      ]),
    )
    const merged: LockedArtifact[] = []
    for (const entry of entries) {
      const key = `${entry.source}:${entry.name}`
      const fresh = ordered.find((artifact) => artifact.name === entry.name && artifact.source === entry.source)
      const kept = fresh ?? previousByKey.get(key)
      if (kept) merged.push(kept)
    }
    lock = {
      server: server
        ? merged.find((artifact) => artifact.name === server.name && artifact.source === server.source)
        : undefined,
      plugins: merged.filter(
        (artifact) => !server || artifact.name !== server.name || artifact.source !== server.source,
      ),
    }
  }
  await writeFile(lockPath, stringify(lock))
  for (const name of result.skipped) console.log(`skipped local ${name}`)
  for (const message of result.errors) console.error(message)
  const pluginCount = lock.plugins.length
  const onlyNote = only.length ? ` (only ${only.join(", ")})` : ""
  const mcNote = ceiling ? ` [minecraft ≤ ${ceiling}]` : ""
  const keptNote = result.errors.length ? ` (${result.errors.length} kept from previous lock)` : ""
  console.log(`wrote ${lockPath}: ${pluginCount} plugins${lock.server ? " and server" : ""}${onlyNote}${mcNote}${keptNote}`)
  return result.errors.length === 0 ? 0 : 1
}

async function download(lockPath: string, outDir: string, serverOut?: string): Promise<number> {
  const { actionsCacheEnabled } = await import("./actions-cache.ts")
  console.log(
    actionsCacheEnabled()
      ? "actions-cache: enabled (per-entry plugin-jar-* keys)"
      : "actions-cache: disabled (no ACTIONS_RUNTIME_TOKEN / CACHE_URL / RESULTS_URL)",
  )
  const lock = parse(await readFile(lockPath, "utf8")) as LockFile
  const errors: string[] = []
  const jobs: { artifact: LockedArtifact; directory: string }[] = []
  for (const artifact of lock.plugins ?? []) jobs.push({ artifact, directory: outDir })
  if (lock.server) jobs.push({ artifact: lock.server, directory: serverOut ?? outDir })
  const remote = jobs.filter(({ artifact }) => artifact.source !== "git")
  const built = jobs.filter(({ artifact }) => artifact.source === "git")
  // Non-Spiget first (parallel), then git builds, then Spiget serial — so a Spiget
  // Cloudflare block does not start after wasting a PlotSquared compile, and warm
  // Actions hits for Spiget jars skip the network entirely.
  const spiget = remote.filter(({ artifact }) => artifact.source === "spiget")
  const otherRemote = remote.filter(({ artifact }) => artifact.source !== "spiget")
  await Promise.all(
    otherRemote.map(async ({ artifact, directory }) => {
      try {
        await downloadArtifact(artifact, directory)
      } catch (error) {
        const message = error instanceof Error ? error.message : String(error)
        errors.push(`${artifact.name}: ${message}`)
      }
    }),
  )
  for (const { artifact, directory } of built) {
    try {
      await downloadArtifact(artifact, directory)
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error)
      errors.push(`${artifact.name}: ${message}`)
    }
  }
  for (const { artifact, directory } of spiget) {
    try {
      await downloadArtifact(artifact, directory)
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error)
      errors.push(`${artifact.name}: ${message}`)
    }
  }
  for (const message of errors) console.error(message)
  return errors.length === 0 ? 0 : 1
}

if (values.help) usage(0)
const command = positionals[0]
if (command === "update") {
  if (!values.desired || !values.lock) usage()
  process.exit(await update(values.desired, values.lock, values.only ?? [], values.minecraft))
}
if (command === "download") {
  if (!values.lock || !values.out) usage()
  process.exit(await download(values.lock, values.out, values["server-out"]))
}
usage()
