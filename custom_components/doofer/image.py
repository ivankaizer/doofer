"""The last screenshot of each screenshot action."""

from __future__ import annotations

from datetime import datetime, timezone

from homeassistant.components.image import ImageEntity
from homeassistant.config_entries import ConfigEntry
from homeassistant.core import HomeAssistant, callback
from homeassistant.helpers.dispatcher import async_dispatcher_connect
from homeassistant.helpers.entity_platform import AddEntitiesCallback

from .const import SCREENSHOT_MODES, SIGNAL_COMPUTER, SIGNAL_NEW_ACTION
from .entity import DooferActionEntity
from .hub import Hub


async def async_setup_entry(hass: HomeAssistant, entry: ConfigEntry, async_add_entities: AddEntitiesCallback) -> None:
    hub: Hub = entry.runtime_data

    @callback
    def add(cid: str, key: str) -> None:
        action = hub.action_config(cid, key) or {}
        if action.get("kind") == "info" and action.get("mode") in SCREENSHOT_MODES:
            async_add_entities([Screenshot(hass, hub, cid, key)])

    entry.async_on_unload(async_dispatcher_connect(hass, SIGNAL_NEW_ACTION, add))


class Screenshot(DooferActionEntity, ImageEntity):
    """Shows the screenshot the last run of the action took."""

    _attr_content_type = "image/jpeg"

    def __init__(self, hass: HomeAssistant, hub: Hub, cid: str, key: str) -> None:
        DooferActionEntity.__init__(self, hub, cid, key)
        ImageEntity.__init__(self, hass)
        self._attr_unique_id = f"{cid}_{key}_image"

    async def async_added_to_hass(self) -> None:
        self.async_on_remove(async_dispatcher_connect(self.hass, SIGNAL_COMPUTER.format(self.cid), self._update))

    @callback
    def _update(self) -> None:
        a = self.computer.actions.get(self.key)
        if a and a.image_at:
            self._attr_image_last_updated = datetime.fromtimestamp(a.image_at, tz=timezone.utc)
        self.async_write_ha_state()

    async def async_image(self) -> bytes | None:
        a = self.computer.actions.get(self.key)
        return a.image if a else None
