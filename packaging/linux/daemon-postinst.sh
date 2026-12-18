#!/bin/sh
# SPDX-License-Identifier: GPL-3.0-or-later
# Creates the relvia system user (for the system-wide service) and lets
# systemd see the units. Nothing is started: choose the per-user service
# (systemctl --user enable --now relviad) or the system one
# (sudo systemctl enable --now relviad).
set -e
if command -v systemd-sysusers >/dev/null 2>&1; then
    systemd-sysusers /usr/lib/sysusers.d/relvia.conf || true
fi
if [ -d /run/systemd/system ]; then
    systemctl daemon-reload || true
fi
exit 0
