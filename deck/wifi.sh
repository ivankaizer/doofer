#!/bin/sh
# Joins the board to a Wi-Fi network through netplan (Armbian minimal has no
# NetworkManager). Asks for the network's name and password, which never
# appear on screen or in the shell's history. Run it with sudo; run it again
# to change the network. The cable keeps working and stays preferred while
# it is plugged in.
set -eu

[ "$(id -u)" -eq 0 ] || { echo "Run it with sudo: sudo sh $0"; exit 1; }
iface=${1:-wlan0}
file=/etc/netplan/20-wifi.yaml

printf 'Wi-Fi name (SSID): '
read -r ssid
printf 'Password: '
stty -echo; read -r pass; stty echo; echo
[ -n "$ssid" ] || { echo "No name given."; exit 1; }

# A YAML double-quoted string: escape backslashes and quotes.
q() { printf '"%s"' "$(printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g')"; }

umask 077
cat >"$file" <<EOF
network:
  version: 2
  renderer: networkd
  wifis:
    $iface:
      dhcp4: true
      dhcp4-overrides:
        route-metric: 600
      access-points:
        $(q "$ssid"):
          password: $(q "$pass")
EOF
chmod 600 "$file"
# Armbian writes to the card only every couple of minutes (commit=120):
# a power cut before that loses the file, and the board boots without Wi-Fi.
sync
netplan apply

printf 'Joining %s' "$ssid"
i=0
while [ $i -lt 30 ]; do
	addr=$(ip -4 -o addr show dev "$iface" 2>/dev/null | awk '{print $4}' | cut -d/ -f1 | head -1)
	[ -n "$addr" ] && break
	printf '.'; sleep 1; i=$((i + 1))
done
echo
if [ -n "${addr:-}" ]; then
	echo "On Wi-Fi: $iface $addr. You can unplug the cable now."
else
	echo "No address on $iface after 30 s. Check the name and password and run it again;"
	echo "the log: journalctl -u wpa_supplicant -u systemd-networkd -b --no-pager | tail -30"
	exit 1
fi
