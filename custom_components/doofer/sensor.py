"""The last answer of each Info action (not screenshots), and the Alt-Tab
list of each window switcher."""

from __future__ import annotations

from datetime import datetime, timezone
from typing import Any

from homeassistant.components.sensor import SensorEntity
from homeassistant.config_entries import ConfigEntry
from homeassistant.core import HomeAssistant, callback
from homeassistant.helpers.dispatcher import async_dispatcher_connect
from homeassistant.helpers.entity_platform import AddEntitiesCallback

from .const import ICON_URL, KIND_WINDOWS, SIGNAL_ADD_ENTITY, SIGNAL_WINDOWS, STATE_APPROVED
from .entity import DooferActionEntity
from .hub import Hub


async def async_setup_entry(hass: HomeAssistant, entry: ConfigEntry, async_add_entities: AddEntitiesCallback) -> None:
    hub: Hub = entry.runtime_data

    @callback
    def add(cid: str, key: str) -> None:
        action = hub.action_config(cid, key) or {}
        cls = WindowsSensor if action.get("kind") == KIND_WINDOWS else InfoSensor
        async_add_entities([cls(hub, cid, key)])

    entry.async_on_unload(async_dispatcher_connect(hass, SIGNAL_ADD_ENTITY.format("sensor"), add))


class InfoSensor(DooferActionEntity, SensorEntity):
    """The first line of the last answer; the whole answer as an attribute."""

    def __init__(self, hub: Hub, cid: str, key: str) -> None:
        super().__init__(hub, cid, key)
        self._attr_unique_id = f"{cid}_{key}_sensor"

    def _last(self) -> dict[str, Any]:
        a = self.computer.actions.get(self.key)
        return (a.last if a else None) or {}

    @property
    def available(self) -> bool:
        return bool(self.config) and self._last().get("status") == "ok"

    @property
    def native_value(self) -> str | None:
        out = (self._last().get("output") or "").strip()
        if not out:
            return None
        return out.splitlines()[0][:255]

    @property
    def extra_state_attributes(self) -> dict[str, Any]:
        last = self._last()
        attrs: dict[str, Any] = {"output": last.get("output")}
        if last.get("finished_at"):
            attrs["finished_at"] = datetime.fromtimestamp(last["finished_at"] / 1000, tz=timezone.utc).isoformat()
        return attrs


class WindowsSensor(DooferActionEntity, SensorEntity):
    """The first windows of the PC's Alt-Tab list, for a deck to show.

    The state is how many there are; the attribute windows holds each one's
    id (what a press sends as its window value), title, app and icon URL.
    Titles change all the time and can be private, so they stay out of the
    recorder.
    """

    _attr_icon = "mdi:dock-window"
    _unrecorded_attributes = frozenset({"windows"})

    def __init__(self, hub: Hub, cid: str, key: str) -> None:
        super().__init__(hub, cid, key)
        self._attr_unique_id = f"{cid}_{key}_sensor"

    async def async_added_to_hass(self) -> None:
        await super().async_added_to_hass()
        self.async_on_remove(
            async_dispatcher_connect(self.hass, SIGNAL_WINDOWS.format(self.cid), self.async_write_ha_state)
        )

    def _approved(self) -> bool:
        a = self.computer.actions.get(self.key)
        return a is not None and a.state == STATE_APPROVED

    @property
    def available(self) -> bool:
        # Like the buttons: available once the PC answered for the action,
        # so the attribute state can say it waits for approval.
        a = self.computer.actions.get(self.key)
        return bool(self.config) and self.computer.online and a is not None and a.state is not None

    @property
    def native_value(self) -> int | None:
        if not self._approved() or self.computer.windows is None:
            return None
        return len(self.computer.windows)

    @property
    def extra_state_attributes(self) -> dict[str, Any]:
        icons = self.computer.icons
        windows = [
            {
                **w,
                "icon": ICON_URL.format(computer=self.cid, icon=w["icon"]) if w["icon"] in icons else None,
            }
            for w in (self.computer.windows or [] if self._approved() else [])
        ]
        a = self.computer.actions.get(self.key)
        return {
            "doofer_computer": self.cid,
            "doofer_windows": True,
            "computer_name": self.computer.name,
            "key": self.key,
            "state": a.state if a and a.state else "unknown",
            "windows": windows,
        }
