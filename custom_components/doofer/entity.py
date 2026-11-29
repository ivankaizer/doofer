"""Shared entity base: one device per PC, updates from the hub."""

from __future__ import annotations

from homeassistant.helpers.device_registry import DeviceInfo
from homeassistant.helpers.dispatcher import async_dispatcher_connect
from homeassistant.helpers.entity import Entity

from .const import DOMAIN, SIGNAL_COMPUTER
from .hub import Computer, Hub


class DooferEntity(Entity):
    """An entity of one PC."""

    _attr_has_entity_name = True
    _attr_should_poll = False

    def __init__(self, hub: Hub, cid: str) -> None:
        self.hub = hub
        self.cid = cid

    @property
    def computer(self) -> Computer:
        return self.hub.computer(self.cid)

    @property
    def device_info(self) -> DeviceInfo:
        c = self.computer
        info = c.info or {}
        return DeviceInfo(
            identifiers={(DOMAIN, self.cid)},
            name=c.name,
            manufacturer="Doofer",
            model=f"doofer agent ({info.get('platform', 'unknown')})",
            sw_version=info.get("version"),
            serial_number=self.cid,
        )

    async def async_added_to_hass(self) -> None:
        self.async_on_remove(
            async_dispatcher_connect(self.hass, SIGNAL_COMPUTER.format(self.cid), self.async_write_ha_state)
        )


class DooferActionEntity(DooferEntity):
    """An entity of one action of a PC."""

    def __init__(self, hub: Hub, cid: str, key: str) -> None:
        super().__init__(hub, cid)
        self.key = key

    @property
    def config(self) -> dict:
        return self.hub.action_config(self.cid, self.key) or {}

    @property
    def name(self) -> str:
        return self.config.get("name", self.key)
