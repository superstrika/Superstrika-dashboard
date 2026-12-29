#!/bin/bash
# Installs the dashboard as a service. Run it on the Pi, as the user that runs the robot:
#     ./deploy/install.sh
set -euo pipefail

dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
user="$(id -un)"
unit=/etc/systemd/system/superstrika-console.service

if [ "$user" = root ]; then
    echo "Run this without sudo, as the user that runs the robot. It asks for sudo when needed." >&2
    exit 1
fi
if [[ "$dir" =~ [[:space:]@\&\|] ]]; then
    echo "The folder name $dir has characters that do not work in a service file." >&2
    exit 1
fi

case "$(uname -m)" in
    aarch64) built="$dir/bin/superstrika-console-arm64" ;;
    armv7l|armv6l) built="$dir/bin/superstrika-console-arm" ;;
    *) echo "This is not a Raspberry Pi." >&2; exit 1 ;;
esac
# A 64-bit kernel can run a 32-bit system.
if [ "$(getconf LONG_BIT)" = 32 ]; then built="$dir/bin/superstrika-console-arm"; fi
if [ ! -f "$built" ]; then
    echo "$built is missing. Build it on your computer with: make pi" >&2
    exit 1
fi

for tool in pinctrl vcgencmd; do
    command -v "$tool" >/dev/null || echo "Note: $tool was not found. Pins or voltage will not be shown."
done
for tool in v4l2-ctl; do
    command -v "$tool" >/dev/null || echo "Note: $tool was not found. For USB camera controls run: sudo apt install v4l-utils"
done

# A running program cannot be overwritten, but it can be replaced.
cp "$built" "$dir/bin/.new"
chmod 755 "$dir/bin/.new"
mv "$dir/bin/.new" "$dir/bin/superstrika-console"

if [ ! -f "$dir/data/auth.json" ]; then
    "$dir/bin/superstrika-console" --set-password
fi

groups=""
for g in gpio i2c spi video render dialout systemd-journal; do
    if getent group "$g" >/dev/null; then groups="$groups $g"; fi
done

sed -e "s|@USER@|$user|" -e "s|@DIR@|$dir|" -e "s|@GROUPS@|${groups# }|" \
    "$dir/deploy/superstrika-console.service" | sudo tee "$unit" >/dev/null

# Only these two commands, for the Reboot and Turn off buttons.
rule="$(mktemp)"
trap 'rm -f "$rule"' EXIT
echo "$user ALL=(root) NOPASSWD: /usr/bin/systemctl reboot, /usr/bin/systemctl poweroff" > "$rule"
sudo visudo -cqf "$rule"
sudo install -m 440 -o root -g root "$rule" /etc/sudoers.d/superstrika-console

if [ ! -d /var/log/journal ] || [ -z "$(ls -A /var/log/journal 2>/dev/null)" ]; then
    echo
    echo "The system log is only kept in memory, so the reason for a sudden reboot is often lost."
    read -r -p "Save up to 50 MB of it on the SD card? This adds a few writes. [y/N] " reply
    if [[ "$reply" =~ ^[Yy] ]]; then
        sudo mkdir -p /etc/systemd/journald.conf.d /var/log/journal
        printf '[Journal]\nStorage=persistent\nSystemMaxUse=50M\n' |
            sudo tee /etc/systemd/journald.conf.d/90-superstrika-console.conf >/dev/null
        sudo systemctl restart systemd-journald
        sudo journalctl --flush
    fi
fi

sudo systemctl daemon-reload
sudo systemctl enable superstrika-console
sudo systemctl restart superstrika-console
sleep 2
if ! systemctl is-active --quiet superstrika-console; then
    echo "The dashboard did not start:" >&2
    sudo journalctl -u superstrika-console -n 20 --no-pager >&2
    exit 1
fi
echo
echo "The dashboard is running, and starts on every boot: http://$(hostname).local:8090"
