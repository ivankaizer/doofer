# Doofer deck

A Stream Deck Neo on a small Linux board (an Orange Pi Zero here) as a remote
for your PCs. Nothing needs the PC to be on: the board talks to Home
Assistant, and it can wake the PC itself.

Home Assistant is the brain. The keys are the **Doofer** integration's
buttons, drawn with the colour and icon given under `look:` in HA's YAML, in
their YAML order. All is first, then each page (`look: {page: …}`) that has a
key. Change an action in HA's YAML and reload, or approve it on the PC, and
the deck shows it within a minute. A press is the `doofer.run` service, so
only the version approved on the PC runs.


## On the deck

| | |
| --- | --- |
| A key | Runs it. While it runs the key is blue; then green with "Done", or for an Info action its answer ("52 °C"), or red with "Failed". The info bar says more. |
| A power key (gold, dashed) | Asks first: the key says "Again?" and a second press within 4 s runs it. |
| A key of an offline PC | Wakes the PC (Wake-on-LAN) if the config has its MAC address, and says "Waking" until the PC is online. A power key never wakes anything. |
| A key waiting for approval | Hatched, "Approve on PC". Pressing it runs nothing. |
| A key that asks for a value | "Needs value", unless `params` in the config (or `press_params` in HA's YAML) gives one. |
| Touch points | Page left and right (they glow when there is more than one screen). |
| Info bar | Each computer with a green or grey dot, the page, and the last answer. Problems with Home Assistant (unreachable, the token refused) are shown in red. |
| Sleep | After `sleep_after` seconds without a press (300 by default; 0 never) the screen and touch lights go dark. The first press only wakes it and runs nothing. |

## Set up

On the board (Debian or Armbian, with the deck plugged in), from a copy of
this folder:

```sh
sh install.sh
```

It installs the packages (Pillow, PyYAML, requests, CairoSVG for the icons,
DejaVu fonts), a udev rule so the deck works without root, a venv with
[python-elgato-streamdeck](https://github.com/abcminiuser/python-elgato-streamdeck),
the program in `~/doofer-deck` (with its icons), and the `doofer-deck`
service. Run it again to update.

Then:

1. **Home Assistant.** Set its address under `home_assistant: url:` in
   `~/.config/doofer-deck/config.yaml`. In HA, your profile, Security, make a
   long-lived access token and put it on the board, alone in
   `~/.config/doofer-deck/ha_token`:

   ```sh
   umask 077; cat > ~/.config/doofer-deck/ha_token   # paste, Enter, Ctrl-D
   ```

   The deck picks it up within a second, without a restart.

2. **Wake-on-LAN** (optional). Under `wake:` in the config, give each
   computer's MAC (by its name), and `wake_broadcast:` for your LAN. The PC
   needs WoL on in the BIOS/UEFI and on its network adapter (Windows: Device
   Manager, the adapter, Power Management and Advanced, "Wake on Magic
   Packet"). The board must be on the same LAN as the PC.

3. **Restart** after changing the config: `sudo systemctl restart doofer-deck`.

`journalctl -u doofer-deck -f` shows each press and what the PC answered.

## How it works

`doofer_deck.py` is one file. `Controller` holds what's on the keys and
decides what a press does; `render_key` and `render_bar` draw; `NeoSurface`
sends images to the deck; `Api` reads Home Assistant. Every 5 s (online or
not) and every 60 s (the layout) it reads `GET /api/states` and picks the
entities with a `doofer_computer` attribute. A press is
`POST /api/services/doofer/run?return_response` with a 25 s wait; the
response is the run. The icons are bundled (`icons.json`, Lucide under ISC,
`LICENSE-lucide`).

The program exits when the deck is unplugged, and systemd starts it again
5 s later.

Tests, without a deck: `python3 -m unittest -v` in this folder.
