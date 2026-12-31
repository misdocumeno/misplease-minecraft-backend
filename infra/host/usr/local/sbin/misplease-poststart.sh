#!/bin/sh
# Runs as docker.service ExecStartPost. Undo the temporary `always` restart
# policy set by misplease-prestop.sh before shutdown.
set -u
DOCKER=/usr/bin/docker
$DOCKER update --restart=unless-stopped \
    misplease-hibernate misplease-proxy misplease-main misplease-tech \
    >/dev/null 2>&1 || true
exit 0
