#!/bin/sh
# Runs as docker.service ExecStop on host shutdown/restart.
# Docker otherwise sends SIGTERM to every container at once, so Redis/DB die
# while main/tech are still disabling plugins; those hooks time out and main
# can sit in Moonrise's 60 s pool wait until stop_grace_period force-kills it.
# Stop the game containers first, with Redis/DB still up, then let systemd
# signal dockerd.
set -u
DOCKER=/usr/bin/docker
log() { echo "misplease-prestop: $*"; }

# `docker stop` marks a container manually stopped, so unless-stopped skips it
# on the next boot. Switch running containers to `always` first (restarted by
# dockerd on boot even after a manual stop); misplease-poststart.sh restores
# `unless-stopped` once dockerd is up.
for name in misplease-hibernate misplease-proxy misplease-main misplease-tech; do
    running=$($DOCKER inspect -f '{{.State.Running}}' "$name" 2>/dev/null || true)
    if [ "$running" = "true" ]; then
        $DOCKER update --restart=always "$name" >/dev/null 2>&1 || true
    fi
done

# Stop the hibernator first so it cannot re-freeze a container mid-stop.
$DOCKER stop -t 10 misplease-hibernate >/dev/null 2>&1 || true

for name in misplease-proxy misplease-main misplease-tech; do
    paused=$($DOCKER inspect -f '{{.State.Paused}}' "$name" 2>/dev/null || true)
    if [ "$paused" = "true" ]; then
        log "unpausing $name"
        $DOCKER unpause "$name" >/dev/null 2>&1 || true
    fi
done

# Proxy first (stop accepting joins), then the backends. Per-container
# stop_grace_period still applies.
for name in misplease-proxy misplease-main misplease-tech; do
    log "stopping $name"
    $DOCKER stop "$name" >/dev/null 2>&1 || true
done
log "game containers stopped"
exit 0
