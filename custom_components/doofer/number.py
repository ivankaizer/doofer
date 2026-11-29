"""A slider for each action that asks for one whole number on each press,
such as a volume level chosen each time."""

from __future__ import annotations

from homeassistant.components.number import NumberEntity, NumberMode
from homeassistant.config_entries import ConfigEntry
from homeassistant.core import HomeAssistant, callback
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers.dispatcher import async_dispatcher_connect
from homeassistant.helpers.entity_platform import AddEntitiesCallback
from homeassistant.helpers.restore_state import RestoreEntity

from .const import PRESS_WAIT, SIGNAL_ADD_ENTITY
from .entity import DooferActionEntity
from .hub import Hub
from .kinds import number_param


async def async_setup_entry(hass: HomeAssistant, entry: ConfigEntry, async_add_entities: AddEntitiesCallback) -> None:
    hub: Hub = entry.runtime_data

    @callback
    def add(cid: str, key: str) -> None:
        async_add_entities([ActionNumber(hub, cid, key)])

    entry.async_on_unload(async_dispatcher_connect(hass, SIGNAL_ADD_ENTITY.format("number"), add))


class ActionNumber(DooferActionEntity, NumberEntity, RestoreEntity):
    """Setting the value presses the action with it. The value shown is the
    last one set from Home Assistant (the PC's own volume is not read)."""

    _attr_mode = NumberMode.SLIDER
    _attr_native_step = 1

    def __init__(self, hub: Hub, cid: str, key: str) -> None:
        super().__init__(hub, cid, key)
        self._attr_unique_id = f"{cid}_{key}_number"
        self._value: float | None = None

    @property
    def _param(self) -> dict:
        return number_param(self.config) or {}

    @property
    def icon(self) -> str | None:
        return "mdi:volume-high" if self.config.get("kind") == "volume" else "mdi:tune-variant"

    @property
    def native_min_value(self) -> float:
        return float(self._param.get("min", 0))

    @property
    def native_max_value(self) -> float:
        return float(self._param.get("max", 100))

    @property
    def native_value(self) -> float | None:
        return self._value

    @property
    def available(self) -> bool:
        a = self.computer.actions.get(self.key)
        return bool(self._param) and self.computer.online and a is not None and a.state is not None

    async def async_added_to_hass(self) -> None:
        await super().async_added_to_hass()
        last = await self.async_get_last_state()
        if last is not None:
            try:
                self._value = float(last.state)
            except ValueError:
                pass

    async def async_set_native_value(self, value: float) -> None:
        name = self._param.get("name")
        if not name:
            raise HomeAssistantError(f"{self.name} no longer takes a value.")
        run = await self.hub.async_run(self.cid, self.key, {name: int(round(value))}, PRESS_WAIT)
        if run["status"] == "timeout":
            raise HomeAssistantError(f"{self.name}: no answer from the PC in time.")
        if run["status"] != "ok":
            raise HomeAssistantError(f"{self.name}: {run['error'] or 'failed'}")
        self._value = float(int(round(value)))
        self.async_write_ha_state()
