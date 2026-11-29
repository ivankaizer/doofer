"""Online sensor of each PC."""

from __future__ import annotations

from homeassistant.components.binary_sensor import BinarySensorDeviceClass, BinarySensorEntity
from homeassistant.config_entries import ConfigEntry
from homeassistant.core import HomeAssistant, callback
from homeassistant.helpers.dispatcher import async_dispatcher_connect
from homeassistant.helpers.entity_platform import AddEntitiesCallback

from .const import SIGNAL_NEW_COMPUTER
from .entity import DooferEntity
from .hub import Hub


async def async_setup_entry(hass: HomeAssistant, entry: ConfigEntry, async_add_entities: AddEntitiesCallback) -> None:
    hub: Hub = entry.runtime_data
    added: set[str] = set()

    @callback
    def add(cid: str) -> None:
        if cid not in added:
            added.add(cid)
            async_add_entities([OnlineSensor(hub, cid)])

    for cid in list(hub.computers):
        add(cid)
    entry.async_on_unload(async_dispatcher_connect(hass, SIGNAL_NEW_COMPUTER, add))


class OnlineSensor(DooferEntity, BinarySensorEntity):
    """Whether the PC's agent is connected to the broker right now."""

    _attr_device_class = BinarySensorDeviceClass.CONNECTIVITY
    _attr_translation_key = "online"

    def __init__(self, hub: Hub, cid: str) -> None:
        super().__init__(hub, cid)
        self._attr_unique_id = f"{cid}_online"

    @property
    def is_on(self) -> bool:
        return self.computer.online

    @property
    def extra_state_attributes(self) -> dict:
        return {"doofer_computer": self.cid, "computer_name": self.computer.name}
