#!/usr/bin/env bash
# Retired: the old installer targeted the root disk and mixed binary deploy
# with configuration publishing. Neither is part of a current release.
set -eu
printf '%s
' 'This installer has been retired. Use deploy/README.md and deploy/migrate-accountd-mnt.sh for /mnt releases.' >&2
exit 64
