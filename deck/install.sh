#!/bin/sh
# Installs or updates the Doofer deck on a Debian-based board (Armbian,
# Raspberry Pi OS), for the user who runs it. Needs sudo for the packages,
# the udev rule and the service. Run it again to update.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
user=$(id -un)
app="$HOME/doofer-deck"
venv="$HOME/deck"
conf="$HOME/.config/doofer-deck"

sudo apt-get install -y --no-install-recommends \
	python3-venv python3-pil python3-requests python3-yaml python3-cairosvg \
	fonts-dejavu-core libhidapi-libusb0

# The deck as a plain user: group plugdev may use Elgato's USB devices.
sudo tee /etc/udev/rules.d/70-streamdeck.rules >/dev/null <<'EOF'
SUBSYSTEM=="usb", ATTRS{idVendor}=="0fd9", GROUP="plugdev", MODE="0660"
KERNEL=="hidraw*", ATTRS{idVendor}=="0fd9", GROUP="plugdev", MODE="0660"
EOF
sudo udevadm control --reload-rules
sudo udevadm trigger --attr-match=idVendor=0fd9 || true
id -nG "$user" | grep -qw plugdev || sudo usermod -aG plugdev "$user"

[ -x "$venv/bin/python" ] || python3 -m venv --system-site-packages "$venv"
"$venv/bin/pip" install --quiet --upgrade 'streamdeck>=0.10,<0.11'

mkdir -p "$app" "$conf"
chmod 700 "$conf"
install -m 644 "$here/doofer_deck.py" "$app/doofer_deck.py"
install -m 644 "$here/icons.json" "$here/LICENSE-lucide" "$app/"
[ -f "$conf/config.yaml" ] || install -m 600 "$here/config.example.yaml" "$conf/config.yaml"

sed -e "s#@USER@#$user#" -e "s#@PYTHON@#$venv/bin/python#" -e "s#@APP@#$app/doofer_deck.py#" \
	"$here/doofer-deck.service" | sudo tee /etc/systemd/system/doofer-deck.service >/dev/null
sudo systemctl daemon-reload
sudo systemctl enable doofer-deck
sudo systemctl restart doofer-deck
# Armbian writes to the card only every couple of minutes (commit=120):
# without this, pulling the power soon after loses what was just installed.
sync

echo
echo "Installed. Settings: $conf/config.yaml"
[ -s "$conf/ha_token" ] || echo "Next: put a Home Assistant long-lived access token in $conf/ha_token (chmod 600) and its url under home_assistant: in $conf/config.yaml."
echo "Log: journalctl -u doofer-deck -f"
