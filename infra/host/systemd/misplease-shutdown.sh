#!/bin/sh
# Unpause hibernated containers so Docker's stop SIGTERM reaches the JVMs.
# Runs from misplease-shutdown.service before docker.service stops.
set -u

ROOT=${MISPLEASE_ROOT:-/home/mis/misplease}
MARKER="$ROOT/.hibernate-shutdown"

# Keep the hibernate agent from re-freezing while the host shuts down.
mkdir -p "$ROOT"
: > "$MARKER"

# Second pass catches a freeze that was already past its marker check when the
# first pass ran.
for pass in 1 2; do
  names=$(docker ps \
    --filter label=com.docker.compose.project=misplease \
    --filter status=paused \
    --format '{{.Names}}' 2>/dev/null) || names=
  for name in $names; do
    echo "unpausing $name"
    docker unpause "$name" >/dev/null 2>&1 || true
  done
  [ "$pass" = 1 ] && sleep 2
done
