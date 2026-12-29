#!/bin/bash
# Removes the service and the sudo rule. Keeps this folder, your settings and the saved system log.
set -euo pipefail
sudo systemctl disable --now superstrika-console || true
sudo rm -f /etc/systemd/system/superstrika-console.service /etc/sudoers.d/superstrika-console
sudo systemctl daemon-reload
echo "The service is removed."
if [ -f /etc/systemd/journald.conf.d/90-superstrika-console.conf ]; then
    echo "The system log is still saved on the SD card. To undo that, delete"
    echo "/etc/systemd/journald.conf.d/90-superstrika-console.conf and reboot."
fi
