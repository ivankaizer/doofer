#!/usr/bin/env python3
"""Doofer deck: a Stream Deck Neo as a remote for your PCs, on a small Linux board.

The keys are the Doofer integration's buttons in Home Assistant. Their
look, order and pages come from the buttons' attributes (GET /api/states),
and a press is the doofer.run service: the same path as a button in HA, so
only what the PC approved runs. The PC and Home Assistant are the brain;
this program only draws keys and presses them.

What the deck adds of its own:

- A power key asks for a second press, like the phone's confirm sheet.
- A key of an offline computer wakes it (Wake-on-LAN) when the config has
  that computer's MAC address. Power keys never wake anything.
- Keys of its own from the config: wake a computer, or call a Home
  Assistant service.

The Neo has 8 keys, an info bar and two touch points. The touch points page
left and right through All and the pages, eight keys at a time; the info
bar shows whether each computer is online and what the last press answered.

Hardware, fonts and the SVG renderer are imported only where they are used,
so the logic can be tested anywhere (test_doofer_deck.py).
"""

from __future__ import annotations

import argparse
import functools
import io
import logging
import os
import re
import signal
import socket
import sys
import threading
import time
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Callable, Optional

log = logging.getLogger("doofer-deck")

DEFAULT_CONFIG = "~/.config/doofer-deck/config.yaml"

KEYS = 8  # the Neo's keys; the touch points come after them, as 8 and 9
TOUCH_LEFT, TOUCH_RIGHT = KEYS, KEYS + 1

ARM_SECONDS = 4.0  # a power key waits this long for its second press
RUN_WAIT = 25  # how long doofer.run waits for the PC's answer, seconds
RUN_GIVE_UP = 600.0  # stop watching a run after this long
COMPUTERS_EVERY = 5.0
LAYOUT_EVERY = 60.0
WAKE_SHOWS = 120.0  # a key says "Waking" at most this long

# The dark theme of the old Doofer app: a key colour
# is a name, the API never sends a hex value.
PALETTE = {
    "red": "#ff8a8e",
    "orange": "#ffa860",
    "yellow": "#f5cf5e",
    "green": "#5fd39b",
    "teal": "#4fd1d9",
    "blue": "#8fbbf5",
    "purple": "#c4a1f5",
    "pink": "#f58fc9",
    "gold": "#e8c876",
}
# A server from before the API had a look: the colour of each kind.
KIND_COLORS = {
    "keys": "red",
    "volume": "blue",
    "open": "green",
    "info": "yellow",
    "script": "purple",
}
INK = "#e7edf2"
MUTED = "#8b98a5"
KEY_BG = "#1f2d3a"
HATCH = "#1a2733"
POWER_BG = "#2a2616"
POWER_HI = "#353019"
GOLD_LINE = "#6a5d2e"
WARN = "#f0c15c"
RUN_BG, RUN_INK = "#172b45", "#8fbbf5"
OK_BG, OK_INK = "#12382a", "#5fd39b"
BAD_BG, BAD_INK = "#3d1c1e", "#ff9a9d"
SCREEN = "#0f171f"
EMPTY_LINE = "#1c2935"
TERM_INK = "#b9f3cf"
LED_ON, LED_OFF = "#3ddc97", "#77838f"
TOUCH_LIT = (36, 70, 130)  # the touch points glow when there is a page that way


# --- config ---


@dataclass
class ExtraKey:
    """A key of the deck's own, from the config."""

    name: str
    wake: str = ""  # wake this computer (its name or id)
    ha: str = ""  # call this Home Assistant service, "domain.service"
    data: dict = field(default_factory=dict)
    icon: str = ""
    color: str = ""
    page: str = ""  # also show it on this page (by name)


@dataclass
class Config:
    brightness: int = 60
    # Wake-on-LAN: computer (name or id) -> MAC address.
    wake: dict = field(default_factory=dict)
    wake_broadcast: list = field(default_factory=lambda: ["255.255.255.255"])
    # Values for keys that ask for one, by action key ("volume") or by
    # "<computer id>/<key>". A key that needs values and has none here is
    # shown but can't be pressed.
    params: dict = field(default_factory=dict)
    keys: list = field(default_factory=list)  # [ExtraKey]
    ha_url: str = ""
    ha_token_file: str = "~/.config/doofer-deck/ha_token"
    # Page left/right: "touch" (the Neo's touch points) or "key" (the last
    # key turns into "next" when there is more than one page).
    nav: str = "touch"
    # Seconds without a press before the deck goes dark (0: never). The
    # press that wakes it only wakes it.
    sleep_after: int = 300


def load_config(path: str) -> Config:
    p = Path(os.path.expanduser(path))
    raw: dict = {}
    if p.exists():
        import yaml

        raw = yaml.safe_load(p.read_text(encoding="utf-8")) or {}
    cfg = Config()
    for name in ("brightness", "ha_token_file", "nav", "sleep_after"):
        if name in raw:
            setattr(cfg, name, raw[name])
    cfg.wake = {str(k): str(v) for k, v in (raw.get("wake") or {}).items()}
    for mac in cfg.wake.values():
        magic_packet(mac)  # a bad MAC fails at start, not at the first press
    b = raw.get("wake_broadcast")
    if b:
        cfg.wake_broadcast = [b] if isinstance(b, str) else list(b)
    cfg.params = {str(k): v for k, v in (raw.get("params") or {}).items()}
    ha = raw.get("home_assistant") or {}
    cfg.ha_url = str(ha.get("url", "")).rstrip("/")
    cfg.ha_token_file = ha.get("token_file", cfg.ha_token_file)
    for k in raw.get("keys") or []:
        extra = ExtraKey(
            name=str(k["name"]),
            wake=str(k.get("wake", "")),
            ha=str(k.get("ha", "")),
            data=dict(k.get("data") or {}),
            icon=str(k.get("icon", "")),
            color=str(k.get("color", "")),
            page=str(k.get("page", "")),
        )
        if bool(extra.wake) == bool(extra.ha):
            raise ValueError(f"key {extra.name!r}: give it either wake or ha")
        if extra.ha and "." not in extra.ha:
            raise ValueError(f"key {extra.name!r}: ha is a service like light.toggle")
        cfg.keys.append(extra)
    cfg.sleep_after = int(cfg.sleep_after or 0)
    if cfg.sleep_after < 0:
        raise ValueError("sleep_after is seconds, 0 for never")
    if cfg.nav not in ("touch", "key"):
        raise ValueError("nav is touch or key")
    return cfg


def read_secret(path: str) -> str:
    try:
        return Path(os.path.expanduser(path)).read_text(encoding="utf-8").strip()
    except OSError:
        return ""


# --- what is on the keys ---


@dataclass
class Button:
    key: str  # "<computer id>/<action key>", or "x0" for the first extra key
    name: str
    kind: str  # an action kind, or for an extra key "wake" / "ha"
    computer_id: str = ""
    computer: str = ""
    approved: bool = True
    power: bool = False
    color: str = ""
    icon: str = ""
    page_id: str = ""  # the page's name; "" for none
    position: int = 0
    params: Optional[dict] = None  # values sent with the run
    needs: bool = False  # it asks for values and the config gives none
    extra: Optional[ExtraKey] = None


def _look(item: dict, kind: str, power: bool) -> dict:
    look = item.get("look") or {}
    color = look.get("color") or ("gold" if power else KIND_COLORS.get(kind, ""))
    return {
        "color": color,
        "icon": look.get("icon", ""),
        "page_id": str(look.get("page_id") or ""),
        "position": int(look.get("position") or 0),
    }


def buttons_from_api(actions: list, params: dict) -> list[Button]:
    """The buttons in their order: by position (YAML order in Home Assistant)."""
    out = []
    for a in actions:
        kind = a.get("kind", "")
        power = bool(a.get("power", kind == "power"))
        key = str(a["id"])
        given = params.get(key, params.get(a.get("key", "")))
        out.append(
            Button(
                key=key,
                name=a.get("name", ""),
                kind=kind,
                computer_id=str(a.get("computer_id") or ""),
                computer=a.get("computer", ""),
                approved=bool(a.get("approved")),
                power=power,
                params=given,
                needs=bool(a.get("params")) and not given and a.get("needs_values") is not False,
                **_look(a, kind, power),
            )
        )
    out.sort(key=lambda b: b.position)
    return out


def extra_buttons(cfg: Config) -> list[Button]:
    out = []
    for i, k in enumerate(cfg.keys):
        kind = "wake" if k.wake else "ha"
        icon = k.icon or ("power" if k.wake else "")
        out.append(Button(key=f"x{i}", name=k.name, kind=kind, color=k.color or ("green" if k.wake else "yellow"), icon=icon, extra=k))
    return out


@dataclass
class View:
    page: str  # "All" or a page's name
    buttons: list  # [Button], at most a screenful
    index: int  # 1-based, within the page
    count: int  # screens of this page

    @property
    def label(self) -> str:
        return self.page if self.count == 1 else f"{self.page} {self.index}/{self.count}"


def build_views(buttons: list[Button], pages: list, extras: list[Button], nav: str = "touch") -> list[View]:
    """All first, then each page that has a key, a screenful at a
    time. With nav "key", the last key pages on when there is more than one
    screen, so a screen holds one key less."""
    groups = [("All", buttons + extras)]
    for p in pages:
        on = [b for b in buttons if b.page_id and b.page_id == str(p["id"])]
        on += [b for b in extras if b.extra and b.extra.page == p["name"]]
        if on:
            groups.append((p["name"], on))

    def split(per: int) -> list[View]:
        views = []
        for name, bs in groups:
            chunks = [bs[i : i + per] for i in range(0, len(bs), per)] or [[]]
            views += [View(name, c, i + 1, len(chunks)) for i, c in enumerate(chunks)]
        return views

    views = split(KEYS)
    if nav == "key" and len(views) > 1:
        views = split(KEYS - 1)
    return views


# --- Wake-on-LAN and Home Assistant ---


def magic_packet(mac: str) -> bytes:
    digits = re.sub(r"[^0-9a-fA-F]", "", mac)
    if len(digits) != 12 or not re.fullmatch(r"[0-9a-fA-F:.-]+", mac.strip()):
        raise ValueError(f"not a MAC address: {mac!r}")
    return b"\xff" * 6 + bytes.fromhex(digits) * 16


def send_wake(mac: str, broadcasts: list, port: int = 9) -> None:
    packet = magic_packet(mac)
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
        s.setsockopt(socket.SOL_SOCKET, socket.SO_BROADCAST, 1)
        for addr in broadcasts:
            s.sendto(packet, (addr, port))


# --- the API ---


class ApiError(Exception):
    def __init__(self, status: int, code: str, message: str):
        super().__init__(message)
        self.status, self.code, self.message = status, code, message


class Unreachable(Exception):
    pass


ICONS_FILE = Path(__file__).with_name("icons.json")


@functools.lru_cache(maxsize=1)
def bundled_icons() -> dict:
    """The built-in icons (Lucide, ISC: LICENSE-lucide) and each kind's glyph,
    as strokes for <svg viewBox="0 0 24 24">."""
    import json

    try:
        data = json.loads(ICONS_FILE.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return {"icons": {}, "kinds": {}}
    return {"icons": data.get("icons") or {}, "kinds": data.get("kinds") or {}}


class Api:
    """Home Assistant's REST API, read the way the deck needs it.

    The Doofer integration's buttons and Online sensors carry
    doofer_computer and the rest of what a key needs in their attributes;
    a press is doofer.run with its response. The methods answer in the
    shape the deck always used (computers, actions, pages, runs)."""

    STATES_FOR = 1.0  # seconds one GET /api/states serves several reads

    def __init__(self, url: str, token: str):
        import requests

        self._requests = requests
        self.url = url
        self.session = requests.Session()
        self.session.headers["Authorization"] = f"Bearer {token}"
        self.session.headers["User-Agent"] = "doofer-deck"
        self._states: list = []
        self._states_at = -1e9

    def _do(self, method: str, path: str, body: Any = None, timeout: float = 15) -> Any:
        try:
            r = self.session.request(method, self.url + path, json=body, timeout=timeout)
        except self._requests.RequestException as e:
            raise Unreachable(str(e)) from e
        try:
            data = r.json()
        except ValueError:
            data = {}
        if r.status_code >= 400:
            message = data.get("message") if isinstance(data, dict) else ""
            raise ApiError(r.status_code, "", message or f"Home Assistant: HTTP {r.status_code}")
        return data

    def states(self) -> list:
        now = time.monotonic()
        if now - self._states_at > self.STATES_FOR:
            self._states, self._states_at = self._do("GET", "/api/states"), now
        return self._states

    def _doofer(self, domain: str) -> list:
        return [
            s
            for s in self.states()
            if s.get("entity_id", "").startswith(domain + ".") and (s.get("attributes") or {}).get("doofer_computer")
        ]

    def computers(self) -> list:
        return [
            {"id": s["attributes"]["doofer_computer"], "name": s["attributes"].get("computer_name", ""),
             "online": s.get("state") == "on"}
            for s in self._doofer("binary_sensor")
        ]

    def actions(self) -> list:
        out = []
        for s in self._doofer("button"):
            a = s["attributes"]
            cid, key = a["doofer_computer"], a.get("key", "")
            look = a.get("look") or {}
            out.append(
                {
                    "id": f"{cid}/{key}",
                    "key": key,
                    "name": a.get("action_name") or a.get("friendly_name", key),
                    "kind": a.get("kind", ""),
                    "computer_id": cid,
                    "computer": a.get("computer_name", ""),
                    "approved": a.get("state") == "approved",
                    "params": a.get("params") or [],
                    # False when Home Assistant gives the values for a press.
                    "needs_values": a.get("needs_values"),
                    "power": bool(a.get("power")),
                    "look": {"color": look.get("color", ""), "icon": look.get("icon", ""),
                             "page_id": look.get("page", ""), "position": int(look.get("position") or 0)},
                }
            )
        return out

    def pages(self) -> list:
        names: list = []
        for a in sorted(self.actions(), key=lambda a: a["look"]["position"]):
            page = a["look"]["page_id"]
            if page and page not in names:
                names.append(page)
        return [{"id": n, "name": n} for n in names]

    def icons(self) -> dict:
        return bundled_icons()

    def run(self, b: Button) -> dict:
        cid, _, key = b.key.partition("/")
        body = {"computer": cid, "action": key, "wait": RUN_WAIT}
        if b.params:
            body["params"] = b.params
        data = self._do("POST", "/api/services/doofer/run?return_response", body, timeout=RUN_WAIT + 10)
        run = (data or {}).get("service_response") or {}
        status = run.get("status", "failed")
        if status == "timeout":
            return {"done": True, "status": "failed", "error": "No answer from the PC in time.", "output": ""}
        return {"done": True, "status": status, "output": run.get("output", ""), "error": run.get("error", ""),
                "image_url": "ha" if run.get("image") else None}

    def run_status(self, run_id) -> dict:
        raise ApiError(404, "not_found", "runs are answered at once")


def call_ha(url: str, token: str, service: str, data: dict) -> None:
    import requests

    domain, name = service.split(".", 1)
    try:
        r = requests.post(
            f"{url}/api/services/{domain}/{name}",
            headers={"Authorization": f"Bearer {token}"},
            json=data,
            timeout=10,
        )
    except requests.RequestException as e:
        raise Unreachable(str(e)) from e
    if r.status_code >= 400:
        raise ApiError(r.status_code, "", f"Home Assistant: HTTP {r.status_code}")


# --- the controller: presses, state, and what to draw ---

NOT_DRAWN = object()  # a place on the deck that was never drawn (None is an empty key)


@dataclass
class Flash:
    """A key's state for a while: armed, running, waking, ok, failed, note."""

    state: str
    text: str = ""
    until: float = 0.0  # 0: until changed


@dataclass
class Message:
    text: str
    until: float


def first_line(s: str, limit: int = 60) -> str:
    for line in (s or "").splitlines():
        if line.strip():
            line = line.strip()
            return line if len(line) <= limit else line[: limit - 1] + "…"
    return ""


class Controller:
    """Everything but the hardware. surface draws (set_key, set_bar,
    set_touch); api talks to Home Assistant. Presses come from the deck's reader
    thread, runs go on threads of their own, the rest from the main loop:
    state changes hold the lock."""

    def __init__(self, cfg: Config, api: Optional[Api], surface, clock: Callable[[], float] = time.monotonic,
                 wake: Callable = send_wake, ha: Callable = call_ha, spawn: Optional[Callable] = None):
        self.cfg, self.api, self.surface, self.clock = cfg, api, surface, clock
        self.wake, self.ha = wake, ha
        self.spawn = spawn or (lambda f, *a: threading.Thread(target=f, args=a, daemon=True).start())
        self.lock = threading.RLock()
        self.buttons: list[Button] = []
        self.extras = extra_buttons(cfg)
        self.pages: list = []
        self.computers: dict[str, dict] = {}
        self.views = build_views([], [], self.extras, cfg.nav)
        self.view = 0
        self.flash: dict[str, Flash] = {}
        self.message: Optional[Message] = None
        self.problem = ""  # why Home Assistant can't be used right now, shown until it clears
        self.icons: dict = {"icons": {}, "kinds": {}}
        self.drawn: dict[int, Any] = {}
        self.last_press = clock()
        self.asleep = False

    # --- from Home Assistant ---

    def refresh_layout(self) -> None:
        actions, pages = self.api.actions(), self.api.pages()
        if not self.icons["icons"] and not self.icons["kinds"]:
            self.icons = self.api.icons()
        with self.lock:
            current = self.views[self.view] if self.views else None
            self.buttons = buttons_from_api(actions, self.cfg.params)
            self.pages = pages
            self.views = build_views(self.buttons, pages, self.extras, self.cfg.nav)
            self.view = 0
            if current:  # stay on the same screen when it is still there
                for i, v in enumerate(self.views):
                    if v.page == current.page and v.index == current.index:
                        self.view = i
                        break
            self.redraw()

    def refresh_computers(self) -> None:
        computers = self.api.computers()
        with self.lock:
            self.computers = {str(c["id"]): c for c in computers}
            for b in self.all_buttons():  # a woken computer is back
                f = self.flash.get(b.key)
                if f and f.state == "waking" and self.online(b):
                    del self.flash[b.key]
            self.redraw()

    def set_problem(self, text: str) -> None:
        with self.lock:
            if text != self.problem:
                self.problem = text
                self.redraw()

    def all_buttons(self) -> list[Button]:
        return self.buttons + self.extras

    def online(self, b: Button) -> bool:
        c = self.computers.get(str(b.computer_id))
        return bool(c and c.get("online"))

    def computer_by_ref(self, ref: str) -> Optional[dict]:
        for c in self.computers.values():
            if str(c["id"]) == ref or c.get("name") == ref:
                return c
        return None

    def wake_mac(self, computer: Optional[dict], ref: str = "") -> str:
        if computer:
            for k in (str(computer["id"]), computer.get("name", "")):
                if k in self.cfg.wake:
                    return self.cfg.wake[k]
        return self.cfg.wake.get(ref, "")

    # --- presses ---

    def press(self, index: int) -> None:
        with self.lock:
            self.last_press = self.clock()
            if self.asleep:  # a press in the dark only wakes the deck
                return self.wake_up()
            if index == TOUCH_LEFT:
                return self.turn(-1)
            if index == TOUCH_RIGHT:
                return self.turn(+1)
            view = self.views[self.view]
            if self.cfg.nav == "key" and len(self.views) > 1 and index == KEYS - 1:
                return self.turn(+1)
            if index >= len(view.buttons):
                return
            b = view.buttons[index]
            now = self.clock()
            f = self.flash.get(b.key)
            if f and f.state in ("running", "waking") and (not f.until or now < f.until):
                return
            if b.extra:
                return self.press_extra(b, now)
            if not b.approved:
                return self.note(b, "Approve on PC", f"{b.name}: waiting for approval on the PC", now)
            if b.needs:
                return self.note(b, "Needs a value", f"{b.name} asks for a value: set a level for the button in Home Assistant (or params: in the config)", now)
            if not self.online(b):
                computer = self.computers.get(str(b.computer_id))
                mac = self.wake_mac(computer)
                if mac and not b.power:
                    return self.start_wake(b, mac, b.computer or "the PC", now)
                return self.note(b, "Offline", f"{b.computer or 'The PC'} is offline", now)
            if b.power and not (f and f.state == "armed" and now < f.until):
                self.flash[b.key] = Flash("armed", "Again?", now + ARM_SECONDS)
                self.say(f"Press again: {b.name}", now, ARM_SECONDS)
                return self.redraw()
            self.flash[b.key] = Flash("running")
            self.redraw()
        self.spawn(self.run, b)

    def press_extra(self, b: Button, now: float) -> None:
        k = b.extra
        if k.wake:
            computer = self.computer_by_ref(k.wake)
            mac = self.wake_mac(computer, k.wake)
            if not mac:
                return self.note(b, "No MAC", f"No MAC address for {k.wake} under wake: in the config", now)
            if computer and computer.get("online"):
                return self.note(b, "Online", f"{computer.get('name', k.wake)} is already on", now)
            return self.start_wake(b, mac, computer.get("name", k.wake) if computer else k.wake, now)
        token = read_secret(self.cfg.ha_token_file)
        if not self.cfg.ha_url or not token:
            return self.note(b, "No HA", "Home Assistant: no url or token in the config", now)
        self.flash[b.key] = Flash("running")
        self.redraw()
        self.spawn(self.run_ha, b, token)

    def start_wake(self, b: Button, mac: str, who: str, now: float) -> None:
        try:
            self.wake(mac, self.cfg.wake_broadcast)
        except OSError as e:
            log.warning("wake %s: %s", who, e)
            return self.note(b, "Failed", f"Wake {who}: {e}", now, state="failed")
        log.info("wake-on-lan sent to %s (%s)", who, mac)
        self.flash[b.key] = Flash("waking", "Waking", now + (5 if b.extra else WAKE_SHOWS))
        self.say(f"Waking {who}…", now, 15)
        self.redraw()

    def note(self, b: Button, text: str, message: str, now: float, state: str = "note") -> None:
        self.flash[b.key] = Flash(state, text, now + 3)
        self.say(message, now, 8)
        self.redraw()

    def say(self, text: str, now: float, seconds: float) -> None:
        self.message = Message(text, now + seconds)

    def turn(self, step: int) -> None:
        if len(self.views) > 1:
            self.view = (self.view + step) % len(self.views)
            self.redraw()

    # --- runs (on a thread) ---

    def run(self, b: Button) -> None:
        state, key_text, said = "failed", "Failed", ""
        try:
            run = self.api.run(b)
            deadline = self.clock() + RUN_GIVE_UP
            while not run.get("done") and self.clock() < deadline:
                run = self.api.run_status(run["id"])
            state, key_text, said = self.outcome(b, run)
        except ApiError as e:
            said = f"{b.name}: {e.message}"
            if e.code == "not_approved":
                key_text = "Approve on PC"
                self.spawn(self.quiet_refresh)
            elif e.status == 429:
                key_text = "Wait"
        except Unreachable:
            key_text, said = "No HA", "Home Assistant is unreachable"
        except Exception as e:  # a press must never leave a key spinning
            log.exception("run %s", b.key)
            said = f"{b.name}: {e}"
        self.finish(b, state, key_text, said)

    def outcome(self, b: Button, run: dict) -> tuple[str, str, str]:
        status = run.get("status", "")
        if not run.get("done"):
            return "note", "Running", f"{b.name} is still running: see Home Assistant"
        if status == "ok":
            out = first_line(run.get("output", ""))
            if run.get("image_url"):
                return "ok", "Done", f"{b.name}: screenshot taken, see Home Assistant"
            if out and b.kind == "info":
                return "ok", first_line(out, 14), f"{b.name}: {out}"
            return "ok", "Done", f"{b.name}: {out}" if out else f"{b.name}: done"
        why = first_line(run.get("error", "")) or first_line(run.get("output", "")) or status
        return "failed", "Failed", f"{b.name}: {why}"

    def run_ha(self, b: Button, token: str) -> None:
        try:
            self.ha(self.cfg.ha_url, token, b.extra.ha, b.extra.data)
            self.finish(b, "ok", "Done", f"{b.name}: done")
        except (ApiError, Unreachable) as e:
            self.finish(b, "failed", "Failed", f"{b.name}: {e}")

    def finish(self, b: Button, state: str, key_text: str, said: str) -> None:
        with self.lock:
            now = self.clock()
            self.flash[b.key] = Flash(state, key_text, now + (6 if state == "failed" else 4))
            if said:
                self.say(said, now, 10)
            log.info("%s %s: %s", b.key, state, said)
            self.redraw()

    def quiet_refresh(self) -> None:
        try:
            self.refresh_layout()
        except (ApiError, Unreachable):
            pass

    # --- time passing ---

    def tick(self) -> None:
        with self.lock:
            now = self.clock()
            for key, f in list(self.flash.items()):
                if f.until and now >= f.until:
                    del self.flash[key]
            if self.message and now >= self.message.until:
                self.message = None
            self.redraw()
            busy = any(f.state in ("running", "waking", "armed") for f in self.flash.values())
            if self.cfg.sleep_after and not self.asleep and not busy and now - self.last_press >= self.cfg.sleep_after:
                self.go_to_sleep()

    # --- sleep ---

    def go_to_sleep(self) -> None:
        log.info("asleep after %d s without a press", self.cfg.sleep_after)
        self.asleep = True
        self.surface.set_brightness(0)
        self.surface.set_touch((0, 0, 0))

    def wake_up(self) -> None:
        log.info("awake")
        self.asleep = False
        self.surface.set_brightness(int(self.cfg.brightness))
        self.surface.set_touch(self.drawn.get("touch", (0, 0, 0)))

    # --- drawing ---

    def key_face(self, b: Optional[Button]) -> Optional[tuple]:
        """Everything a key's image depends on: drawn again only when it changes."""
        if b is None:
            return None
        f = self.flash.get(b.key)
        online = True if b.extra else self.online(b)
        icon = self.icons["icons"].get(b.icon) or self.icons["kinds"].get(b.icon or b.kind, "")
        return (b.name, b.kind, b.color, icon, b.power, b.approved, b.needs, online,
                f.state if f else "", f.text if f else "")

    def bar_face(self) -> tuple:
        view = self.views[self.view]
        computers = tuple((c.get("name", ""), bool(c.get("online"))) for c in self.computers.values())
        msg = self.message.text if self.message else ""
        return (computers, view.label, len(self.views) > 1, msg, self.problem)

    def redraw(self) -> None:
        view = self.views[self.view]
        for i in range(KEYS):
            b = view.buttons[i] if i < len(view.buttons) else None
            face = self.key_face(b)
            if self.cfg.nav == "key" and len(self.views) > 1 and i == KEYS - 1:
                face = ("next", self.views[(self.view + 1) % len(self.views)].label)
            if self.drawn.get(i, NOT_DRAWN) != face:
                self.drawn[i] = face
                self.surface.set_key(i, face)
        face = self.bar_face()
        if self.drawn.get("bar") != face:
            self.drawn["bar"] = face
            self.surface.set_bar(face)
            lit = TOUCH_LIT if len(self.views) > 1 and self.cfg.nav == "touch" else (0, 0, 0)
            if self.drawn.get("touch") != lit:
                self.drawn["touch"] = lit
                if not self.asleep:  # dark while asleep; wake_up lights them
                    self.surface.set_touch(lit)


# --- images ---


@functools.lru_cache(maxsize=None)
def font(size: int, bold: bool = False, mono: bool = False):
    from PIL import ImageFont

    names = ["DejaVuSansMono-Bold.ttf" if bold else "DejaVuSansMono.ttf"] if mono else \
        ["DejaVuSans-Bold.ttf" if bold else "DejaVuSans.ttf"]
    for d in ("/usr/share/fonts/truetype/dejavu", "/usr/share/fonts/dejavu", str(Path(__file__).parent / "fonts")):
        for n in names:
            try:
                return ImageFont.truetype(os.path.join(d, n), size)
            except OSError:
                pass
    return ImageFont.load_default()


def plain(text: str, fnt) -> str:
    """Text the font can draw. Without DejaVu, Pillow's own bitmap font knows
    only Latin-1, and anything else would raise."""
    if hasattr(fnt, "path"):  # a TrueType font
        return text
    text = text.replace("…", "...").replace("›", ">")
    return text.encode("latin-1", "replace").decode("latin-1")


@functools.lru_cache(maxsize=256)
def glyph(body: str, color: str, size: int):
    """An icon or kind glyph (24x24 strokes, like the app's .glyph), or None
    without an SVG renderer."""
    if not body:
        return None
    try:
        import cairosvg
    except ImportError:
        return None
    from PIL import Image

    svg = (f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="{size}" height="{size}" '
           f'fill="none" stroke="{color}" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">{body}</svg>')
    png = cairosvg.svg2png(bytestring=svg.encode("utf-8"))
    return Image.open(io.BytesIO(png)).convert("RGBA")


def fit(draw, text: str, fnt, width: int, lines: int) -> list[str]:
    """Words onto at most this many lines; what doesn't fit ends in an ellipsis."""

    ellipsis = plain("…", fnt)

    def wide(s: str) -> float:
        return draw.textlength(s, font=fnt)

    def clip(s: str) -> str:
        if wide(s) <= width:
            return s
        while s and wide(s + ellipsis) > width:
            s = s[:-1]
        return s.rstrip() + ellipsis

    words, out = plain(text, fnt).split(), []
    while words and len(out) < lines:
        line = words.pop(0)
        while words and wide(line + " " + words[0]) <= width:
            line += " " + words.pop(0)
        out.append(line)
    if words:  # more than fits: the last line runs over, and is clipped
        out[-1] += " " + " ".join(words)
    return [clip(line) for line in out]


def blend(color: str, toward: str, amount: float) -> str:
    a = [int(color[i : i + 2], 16) for i in (1, 3, 5)]
    b = [int(toward[i : i + 2], 16) for i in (1, 3, 5)]
    return "#" + "".join(f"{round(x + (y - x) * amount):02x}" for x, y in zip(a, b))


def render_key(face: Optional[tuple], size: int = 96):
    from PIL import Image, ImageDraw

    img = Image.new("RGB", (size, size), "black")
    d = ImageDraw.Draw(img)
    if face is None:  # an empty place: a dark tile, so the deck looks on
        d.rounded_rectangle((6, 6, size - 7, size - 7), radius=12, outline=EMPTY_LINE, width=2)
        return img
    if face[0] == "next":
        d.rectangle((0, 0, size, size), fill=KEY_BG)
        d.text((size / 2, size / 2 - 8), plain("›", font(40, True)), font=font(40, True), fill=INK, anchor="mm")
        for i, line in enumerate(fit(d, face[1], font(12), size - 12, 2)):
            d.text((size / 2, size - 26 + i * 14), line, font=font(12), fill=MUTED, anchor="mm")
        return img
    name, kind, color, icon, power, approved, needs, online, state, text = face
    accent = PALETTE.get(color, INK)
    bg = POWER_BG if power else KEY_BG
    ink = INK
    if state == "armed":
        bg = POWER_HI
    elif state == "running" or state == "waking":
        bg = RUN_BG
    elif state == "ok":
        bg = OK_BG
    elif state == "failed":
        bg = BAD_BG
    d.rectangle((0, 0, size, size), fill=bg)
    if not approved and not state:
        for x in range(-size, size, 12):  # hatched, like a pending key on the phone
            d.line((x, size, x + size, 0), fill=HATCH, width=5)
    if power:  # dashed gold border
        for i in range(0, size, 10):
            for box in ((i, 1, i + 5, 1), (i, size - 2, i + 5, size - 2), (1, i, 1, i + 5), (size - 2, i, size - 2, i + 5)):
                d.line(box, fill=GOLD_LINE, width=2)
    dim = not online or not approved or needs
    if dim and not state:
        accent, ink = blend(accent, bg, 0.55), blend(INK, bg, 0.45)
    g = glyph(icon, accent, 34)
    if g is not None:
        img.paste(g, (9, 9), g)
    if not power:  # the colour bar in the top right corner
        d.rounded_rectangle((size - 30, 10, size - 10, 14), radius=2, fill=accent)
    if state:
        note_ink = {"armed": PALETTE["gold"], "running": RUN_INK, "waking": RUN_INK, "ok": OK_INK, "failed": BAD_INK}.get(state, WARN)
        label = text or {"running": "Running…", "waking": "Waking…"}.get(state, "")
        fnt = font(14, True)
        lines = fit(d, label, fnt, size - 14, 2)
        y = size - 10 - 17 * len(lines)
        for line in lines:
            d.text((8, y), line, font=fnt, fill=note_ink)
            y += 17
        return img
    fnt = font(13, True)
    lines = fit(d, name, fnt, size - 14, 2)
    note = "Approve on PC" if not approved else ("Offline" if not online else ("Needs value" if needs else ""))
    y = size - 9 - 16 * len(lines) - (13 if note else 0)
    for line in lines:
        d.text((8, y), line, font=fnt, fill=ink)
        y += 16
    if note:
        d.text((8, y + 1), plain(note, font(10)), font=font(10), fill=WARN if not approved or needs else MUTED)
    return img


def render_bar(face: tuple, width: int = 248, height: int = 58):
    from PIL import Image, ImageDraw

    computers, label, paged, msg, problem = face
    img = Image.new("RGB", (width, height), SCREEN)
    d = ImageDraw.Draw(img)
    x = 8
    shown = computers or (("Home Assistant", False),)
    for name, online in shown:
        d.ellipse((x, 9, x + 8, 17), fill=LED_ON if online else LED_OFF)
        x += 13
        fnt = font(14, True)
        room = width - x - (d.textlength(plain(label, font(11)), font=font(11)) + 14 if paged else 8)
        fitted = fit(d, name, fnt, max(int(room), 20), 1)
        d.text((x, 5), fitted[0] if fitted else "", font=fnt, fill=INK)
        x += d.textlength(fitted[0] if fitted else "", font=fnt) + 12
        if x > width - 60:
            break
    if paged:
        d.text((width - 6, 7), plain(label, font(11)), font=font(11), fill=MUTED, anchor="ra")
    line = problem or msg or ("" if paged else label)
    if not line and computers:
        on = [n for n, o in computers if o]
        line = "online" if len(on) == len(computers) else "offline" if not on else f"{len(on)} of {len(computers)} online"
    ink = BAD_INK if problem else (TERM_INK if msg else MUTED)
    fnt = font(12, mono=True)
    for i, text in enumerate(fit(d, line, fnt, width - 14, 2)):
        d.text((8, 25 + i * 15), text, font=fnt, fill=ink)
    return img


# --- the hardware ---


class NeoSurface:
    def __init__(self, deck):
        from StreamDeck.ImageHelpers import PILHelper

        self.deck, self.helper = deck, PILHelper
        w, h = deck.key_image_format()["size"]
        self.key_size = w
        self.has_screen = deck.is_visual() and hasattr(deck, "screen_image_format") and deck.screen_image_format()["size"][0] > 0
        self.touch = deck.touch_key_count() if hasattr(deck, "touch_key_count") else 0

    def set_key(self, i: int, face) -> None:
        image = self.helper.to_native_key_format(self.deck, render_key(face, self.key_size))
        with self.deck:
            self.deck.set_key_image(i, image)

    def set_bar(self, face) -> None:
        if not self.has_screen:
            return
        w, h = self.deck.screen_image_format()["size"]
        image = self.helper.to_native_screen_format(self.deck, render_bar(face, w, h))
        with self.deck:
            self.deck.set_screen_image(image)

    def set_brightness(self, percent: int) -> None:
        with self.deck:
            self.deck.set_brightness(percent)

    def set_touch(self, rgb) -> None:
        for i in range(self.touch):
            try:
                with self.deck:
                    self.deck.set_key_color(KEYS + i, *rgb)
            except Exception as e:  # not every firmware lights them
                log.debug("touch colour: %s", e)
                return


def open_deck():
    from StreamDeck.DeviceManager import DeviceManager

    decks = [d for d in DeviceManager().enumerate() if d.is_visual()]
    if not decks:
        return None
    deck = decks[0]
    deck.open()
    deck.reset()
    log.info("%s, serial %s, firmware %s, %d keys + %d touch",
             deck.deck_type(), deck.get_serial_number(), deck.get_firmware_version(),
             deck.key_count(), deck.touch_key_count() if hasattr(deck, "touch_key_count") else 0)
    return deck


def main(argv=None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--config", default=DEFAULT_CONFIG)
    ap.add_argument("-v", "--verbose", action="store_true")
    args = ap.parse_args(argv)
    logging.basicConfig(level=logging.DEBUG if args.verbose else logging.INFO,
                        format="%(levelname)s %(message)s")
    logging.getLogger("urllib3").setLevel(logging.WARNING)
    logging.getLogger("PIL").setLevel(logging.WARNING)
    cfg = load_config(args.config)

    deck = open_deck()
    if deck is None:
        log.error("no Stream Deck found (is it plugged in, and is the udev rule in place?)")
        return 1
    stop = threading.Event()
    signal.signal(signal.SIGTERM, lambda *_: stop.set())
    signal.signal(signal.SIGINT, lambda *_: stop.set())
    try:
        deck.set_brightness(int(cfg.brightness))
        surface = NeoSurface(deck)
        ctl = Controller(cfg, None, surface)
        ctl.set_problem("Connecting to Home Assistant…")

        def on_key(_deck, key, pressed):
            if pressed:
                log.debug("key %d", key)
                try:
                    ctl.press(key)
                except Exception:
                    log.exception("press %d", key)

        deck.set_key_callback(on_key)
        token, next_computers, next_layout = None, 0.0, 0.0  # None: not read yet
        while not stop.is_set():
            if not deck.connected():
                log.error("the Stream Deck went away")
                return 1
            now = time.monotonic()
            t = read_secret(cfg.ha_token_file)
            if t != token:  # a new token: start over with it
                token, next_computers, next_layout = t, 0.0, 0.0
                ctl.api = Api(cfg.ha_url, token) if token and cfg.ha_url else None
                if not cfg.ha_url:
                    ctl.set_problem("No Home Assistant: set home_assistant: url in the config")
                elif not token:
                    ctl.set_problem(f"No Home Assistant token: put one in {cfg.ha_token_file}")
            if ctl.api and now >= next_computers:
                next_computers = now + COMPUTERS_EVERY
                try:
                    if now >= next_layout:
                        ctl.refresh_layout()
                        next_layout = now + LAYOUT_EVERY
                    ctl.refresh_computers()
                    ctl.set_problem("")
                except Unreachable:
                    ctl.set_problem("Home Assistant is unreachable")
                except ApiError as e:
                    ctl.set_problem("The Home Assistant token was refused" if e.status == 401 else f"Home Assistant: {e.message}")
                    if e.status == 401:
                        next_computers = now + 30
            ctl.tick()
            stop.wait(0.25)
        return 0
    finally:
        try:
            with deck:
                deck.reset()
            deck.close()
        except Exception:
            pass


if __name__ == "__main__":
    sys.exit(main())
