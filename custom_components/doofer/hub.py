"""The integration's side of the doofer protocol.

The agent on each PC speaks doofer's own protocol over MQTT and knows
nothing about Home Assistant (see spec/SPEC-mqtt-link.md and
spec/SPEC-agent-actions.md in the repository). The hub subscribes to every
PC's topics, keeps what they say, publishes the actions made in the UI or
written in YAML, and presses them. The agent stays the judge: it runs only
versions approved on the PC, so nothing here decides what may run.
"""

from __future__ import annotations

import asyncio
from collections import OrderedDict
from dataclasses import dataclass, field
import hashlib
import json
import logging
import re
import time
from typing import Any
import uuid

from homeassistant.components import mqtt
from homeassistant.core import HomeAssistant, callback
from homeassistant.helpers import entity_registry as er
from homeassistant.helpers.dispatcher import async_dispatcher_send

from .const import (
    CONF_PRESS_PARAMS,
    MAX_ICONS,
    MAX_WINDOWS,
    PREFIX,
    PROTOCOL,
    SIGNAL_COMPUTER,
    SIGNAL_ADD_ENTITY,
    SIGNAL_NEW_COMPUTER,
    SIGNAL_WINDOWS,
    STATE_APPROVED,
)
from .kinds import ACTION_PLATFORMS, wants

_LOGGER = logging.getLogger(__name__)

ID_RE = re.compile(r"^[0-9a-f]{16}$")
KEY_RE = re.compile(r"^[a-z0-9_]{1,64}$")
WINDOW_ID_RE = re.compile(r"^[1-9][0-9]{0,19}$")
ICON_RE = re.compile(r"^[0-9a-f]{16}$")
MAX_ICON_BYTES = 512 * 1024


def icon_id(png: bytes) -> str:
    """The id an icon is published under: the start of its SHA-256."""
    return hashlib.sha256(png).hexdigest()[:16]


def parse_windows(payload: str) -> list[dict[str, str]] | None:
    """The Alt-Tab list as the agent published it, checked; None if unreadable."""
    try:
        data = json.loads(payload)
    except ValueError:
        return None
    items = data.get("windows") if isinstance(data, dict) else None
    if not isinstance(items, list):
        return None
    out = []
    for w in items[:MAX_WINDOWS]:
        if not isinstance(w, dict) or not WINDOW_ID_RE.match(str(w.get("id", ""))):
            continue
        icon = str(w.get("icon") or "")
        out.append(
            {
                "id": str(w["id"]),
                "title": str(w.get("title") or "")[:256],
                "app": str(w.get("app") or "")[:64],
                "icon": icon if ICON_RE.match(icon) else "",
            }
        )
    return out

# Fields of a definition the agent knows; anything else (look, press_params) stays here.
DEFINITION_FIELDS = (
    "name",
    "kind",
    "mode",
    "target",
    "shell",
    "script",
    "keys",
    "level",
    "args",
    "params",
    "timeout_seconds",
)


def definition_payload(action: dict[str, Any]) -> str:
    """Return the JSON the agent gets for an action."""
    body = {k: action[k] for k in DEFINITION_FIELDS if k in action and action[k] not in (None, "", [])}
    if "timeout_seconds" not in body:
        if action.get("kind") == "power":
            body["timeout_seconds"] = 10
        elif action.get("kind") == "info" and str(action.get("mode", "")).startswith("screenshot"):
            body["timeout_seconds"] = 20
        else:
            body["timeout_seconds"] = 30
    return json.dumps(body, ensure_ascii=False, separators=(",", ":"))


@dataclass
class ActionState:
    """What the PC said about one action."""

    state: str | None = None  # approved, pending, invalid; None: not answered yet
    hash: str | None = None
    fingerprint: str | None = None
    error: str | None = None
    last: dict[str, Any] | None = None
    image: bytes | None = None
    image_at: float | None = None


@dataclass
class Computer:
    """One PC as its topics describe it."""

    id: str
    info: dict[str, Any] | None = None
    online: bool = False
    actions: dict[str, ActionState] = field(default_factory=dict)
    on_broker: set[str] = field(default_factory=set)  # keys with a retained definition
    # The Alt-Tab list while a windows action is approved (None: none
    # published), and the icons it refers to by id.
    windows: list[dict[str, str]] | None = None
    icons: OrderedDict[str, bytes] = field(default_factory=OrderedDict)

    @property
    def name(self) -> str:
        if self.info and self.info.get("name"):
            return str(self.info["name"])
        return f"PC {self.id[:6]}"

    def action(self, key: str) -> ActionState:
        return self.actions.setdefault(key, ActionState())


class Hub:
    """Keeps every PC's state and talks to the agents."""

    def __init__(self, hass: HomeAssistant) -> None:
        self.hass = hass
        self.computers: dict[str, Computer] = {}
        # computer id -> key -> the action, from YAML and the UI
        self.configured: dict[str, dict[str, dict[str, Any]]] = {}
        self._unsubscribe: list = []
        self._waiting: dict[str, asyncio.Future] = {}
        self._images: dict[str, bytes] = {}  # run id -> image, until its result
        # platform -> (computer id, key) of the action entities made
        self._entities: dict[str, set[tuple[str, str]]] = {p: set() for p in ACTION_PLATFORMS}

    def computer(self, cid: str) -> Computer:
        c = self.computers.get(cid)
        if c is None:
            c = self.computers[cid] = Computer(cid)
            async_dispatcher_send(self.hass, SIGNAL_NEW_COMPUTER, cid)
        return c

    def _changed(self, cid: str) -> None:
        async_dispatcher_send(self.hass, SIGNAL_COMPUTER.format(cid))

    async def async_start(self) -> None:
        """Subscribe to every PC's topics."""
        subs = (
            (f"{PREFIX}/+/info", self._on_info, "utf-8"),
            (f"{PREFIX}/+/status", self._on_status, "utf-8"),
            (f"{PREFIX}/+/actions/+/state", self._on_state, "utf-8"),
            (f"{PREFIX}/+/actions/+/last", self._on_last, "utf-8"),
            (f"{PREFIX}/+/actions/+/definition", self._on_definition, "utf-8"),
            (f"{PREFIX}/+/runs/+", self._on_run, "utf-8"),
            (f"{PREFIX}/+/runs/+/image", self._on_image, None),
            (f"{PREFIX}/+/windows", self._on_windows, "utf-8"),
            (f"{PREFIX}/+/icons/+", self._on_icon, None),
        )
        for topic, handler, encoding in subs:
            self._unsubscribe.append(await mqtt.async_subscribe(self.hass, topic, handler, qos=1, encoding=encoding))

    async def async_stop(self) -> None:
        for unsub in self._unsubscribe:
            unsub()
        self._unsubscribe.clear()
        for fut in self._waiting.values():
            if not fut.done():
                fut.cancel()

    # --- configured actions ---

    async def async_apply(self, configured: dict[str, dict[str, dict[str, Any]]]) -> None:
        """Take every configured action (computer id -> key -> action) and
        publish it to its PC; clear what is no longer configured."""
        self.configured = {cid: dict(actions) for cid, actions in configured.items()}
        for cid, actions in self.configured.items():
            self.computer(cid)
            for key, action in actions.items():
                for platform in ACTION_PLATFORMS:
                    if wants(platform, action) and (cid, key) not in self._entities[platform]:
                        self._entities[platform].add((cid, key))
                        async_dispatcher_send(self.hass, SIGNAL_ADD_ENTITY.format(platform), cid, key)
                await mqtt.async_publish(
                    self.hass, f"{PREFIX}/{cid}/actions/{key}/definition", definition_payload(action), qos=1, retain=True
                )
        # Entities an action no longer has: it is gone, or it changed kind.
        registry = er.async_get(self.hass)
        for platform, made in self._entities.items():
            for cid, key in list(made):
                action = self.action_config(cid, key)
                if action is not None and wants(platform, action):
                    continue
                made.discard((cid, key))
                entity_id = registry.async_get_entity_id(platform, "doofer", f"{cid}_{key}_{platform}")
                if entity_id:
                    registry.async_remove(entity_id)
        # Keys on the broker no longer configured.
        for cid, c in self.computers.items():
            for key in list(c.on_broker):
                if key not in self.configured.get(cid, {}):
                    await self._clear_definition(cid, key)
        for cid in self.computers:
            self._changed(cid)

    async def _clear_definition(self, cid: str, key: str) -> None:
        _LOGGER.info("Removing action %s from %s: it is no longer configured", key, cid)
        await mqtt.async_publish(self.hass, f"{PREFIX}/{cid}/actions/{key}/definition", "", qos=1, retain=True)

    def action_config(self, cid: str, key: str) -> dict[str, Any] | None:
        return self.configured.get(cid, {}).get(key)

    def position(self, cid: str, key: str) -> int:
        """Where the action is among its PC's: the order keys are shown in."""
        for i, k in enumerate(self.configured.get(cid, {})):
            if k == key:
                return i
        return 0

    # --- messages ---

    @staticmethod
    def _parts(topic: str) -> list[str] | None:
        parts = topic.split("/")
        if len(parts) < 3 or parts[0] != PREFIX or not ID_RE.match(parts[1]):
            return None
        return parts

    @callback
    def _on_info(self, msg) -> None:
        parts = self._parts(msg.topic)
        if parts is None:
            return
        cid = parts[1]
        if not msg.payload:
            if cid in self.computers:
                self.computers[cid].info = None
                self.computers[cid].online = False
                self._changed(cid)
            return
        try:
            info = json.loads(msg.payload)
        except ValueError:
            _LOGGER.warning("Unreadable info from %s", cid)
            return
        if not isinstance(info, dict):
            return
        if info.get("protocol") != PROTOCOL:
            _LOGGER.warning("%s speaks protocol %s; this integration speaks %s", cid, info.get("protocol"), PROTOCOL)
        c = self.computer(cid)
        c.info = info
        self._changed(cid)

    @callback
    def _on_status(self, msg) -> None:
        parts = self._parts(msg.topic)
        if parts is None:
            return
        c = self.computer(parts[1])
        c.online = msg.payload == "online"
        self._changed(c.id)

    def _action_topic(self, msg) -> tuple[str, str] | None:
        parts = self._parts(msg.topic)
        if parts is None or len(parts) != 5 or parts[2] != "actions" or not KEY_RE.match(parts[3]):
            return None
        return parts[1], parts[3]

    @callback
    def _on_state(self, msg) -> None:
        ids = self._action_topic(msg)
        if ids is None:
            return
        cid, key = ids
        a = self.computer(cid).action(key)
        if not msg.payload:
            a.state = a.hash = a.fingerprint = a.error = None
        else:
            try:
                st = json.loads(msg.payload)
            except ValueError:
                return
            a.state, a.hash = st.get("state"), st.get("hash")
            a.fingerprint, a.error = st.get("fingerprint"), st.get("error") or None
        self._changed(cid)

    @callback
    def _on_last(self, msg) -> None:
        ids = self._action_topic(msg)
        if ids is None:
            return
        cid, key = ids
        a = self.computer(cid).action(key)
        try:
            a.last = json.loads(msg.payload) if msg.payload else None
        except ValueError:
            return
        self._changed(cid)

    @callback
    def _on_definition(self, msg) -> None:
        ids = self._action_topic(msg)
        if ids is None:
            return
        cid, key = ids
        c = self.computer(cid)
        if not msg.payload:
            c.on_broker.discard(key)
            return
        c.on_broker.add(key)
        if key not in self.configured.get(cid, {}):
            self.hass.async_create_task(self._clear_definition(cid, key))

    @callback
    def _on_windows(self, msg) -> None:
        parts = self._parts(msg.topic)
        if parts is None or len(parts) != 3:
            return
        c = self.computer(parts[1])
        windows = parse_windows(msg.payload) if msg.payload else None
        if msg.payload and windows is None:
            _LOGGER.warning("Unreadable window list from %s", c.id)
            return
        if windows != c.windows:
            c.windows = windows
            async_dispatcher_send(self.hass, SIGNAL_WINDOWS.format(c.id))

    @callback
    def _on_icon(self, msg) -> None:
        parts = self._parts(msg.topic)
        if parts is None or len(parts) != 4 or not ICON_RE.match(parts[3]):
            return
        c = self.computer(parts[1])
        icon, png = parts[3], bytes(msg.payload)
        if not png:
            c.icons.pop(icon, None)
            return
        if len(png) > MAX_ICON_BYTES or icon_id(png) != icon:
            return
        c.icons[icon] = png
        c.icons.move_to_end(icon)
        while len(c.icons) > MAX_ICONS:
            c.icons.popitem(last=False)
        async_dispatcher_send(self.hass, SIGNAL_WINDOWS.format(c.id))

    @callback
    def _on_image(self, msg) -> None:
        parts = self._parts(msg.topic)
        if parts is None or len(parts) != 5 or parts[2] != "runs":
            return
        self._images[parts[3]] = bytes(msg.payload)
        # Images whose result never comes must not pile up.
        while len(self._images) > 8:
            self._images.pop(next(iter(self._images)))

    @callback
    def _on_run(self, msg) -> None:
        parts = self._parts(msg.topic)
        if parts is None or len(parts) != 4 or parts[2] != "runs":
            return
        try:
            run = json.loads(msg.payload)
        except ValueError:
            return
        if run.get("status") == "running":
            return
        cid, run_id = parts[1], parts[3]
        image = self._images.pop(run_id, None)
        key = run.get("key")
        if image is not None and key and KEY_RE.match(key):
            a = self.computer(cid).action(key)
            a.image, a.image_at = image, time.time()
            self._changed(cid)
        fut = self._waiting.get(run_id)
        if fut is not None and not fut.done():
            fut.set_result(run)

    # --- presses ---

    async def async_run(self, cid: str, key: str, params: dict[str, Any] | None, wait: float) -> dict[str, Any]:
        """Press an action and wait up to wait seconds for its result."""
        c = self.computers.get(cid)
        action = self.action_config(cid, key)
        if c is None or action is None:
            return _failed("", f"Doofer has no action {key!r} for computer {cid}.")
        # Values not given take the action's values for a button press, so a
        # deck or an automation presses it as its button does.
        params = {**(action.get(CONF_PRESS_PARAMS) or {}), **(params or {})}
        a = c.actions.get(key)
        if a is None or a.state is None or not a.hash:
            return _failed("", "The PC has not answered for this action yet (is it online and linked?).")
        if a.state != STATE_APPROVED:
            what = "is waiting for approval on the PC" if a.state == "pending" else f"is invalid: {a.error}"
            return _failed("", f"This action {what}.")
        if not c.online:
            return _failed("", "The PC is offline, so nothing was run.")
        run_id = uuid.uuid4().hex[:20]
        press = {"run_id": run_id, "key": key, "hash": a.hash, "params": params or {}, "sent_at": int(time.time() * 1000)}
        fut: asyncio.Future = self.hass.loop.create_future()
        self._waiting[run_id] = fut
        try:
            await mqtt.async_publish(self.hass, f"{PREFIX}/{cid}/run", json.dumps(press), qos=1, retain=False)
            try:
                run = await asyncio.wait_for(fut, timeout=wait)
            except TimeoutError:
                return {"run_id": run_id, "status": "timeout", "output": "", "error": "No answer from the PC in time.", "exit_code": None, "image": False}
        finally:
            self._waiting.pop(run_id, None)
        return {
            "run_id": run_id,
            "status": run.get("status"),
            "output": run.get("output", ""),
            "error": run.get("error", ""),
            "exit_code": run.get("exit_code"),
            "image": bool(run.get("image")),
        }


def _failed(run_id: str, error: str) -> dict[str, Any]:
    return {"run_id": run_id, "status": "failed", "output": "", "error": error, "exit_code": None, "image": False}
