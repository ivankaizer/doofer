"""The last answer of each Info action (not screenshots)."""

from __future__ import annotations

from datetime import datetime, timezone
from typing import Any

from homeassistant.components.sensor import SensorEntity
from homeassistant.config_entries import ConfigEntry
from homeassistant.core import HomeAssistant, callback
from homeassistant.helpers.dispatcher import async_dispatcher_connect
from homeassistant.helpers.entity_platform import AddEntitiesCallback

from .const import SIGNAL_ADD_ENTITY
from .entity import DooferActionEntity
from .hub import Hub


async def async_setup_entry(hass: HomeAssistant, entry: ConfigEntry, async_add_entities: AddEntitiesCallback) -> None:
    hub: Hub = entry.runtime_data

    @callback
    def add(cid: str, key: str) -> None:
        async_add_entities([InfoSensor(hub, cid, key)])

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
