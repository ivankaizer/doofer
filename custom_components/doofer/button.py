"""A button for each action."""

from __future__ import annotations

from typing import Any

from homeassistant.components.button import ButtonEntity
from homeassistant.config_entries import ConfigEntry
from homeassistant.core import HomeAssistant, callback
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers.dispatcher import async_dispatcher_connect
from homeassistant.helpers.entity_platform import AddEntitiesCallback

from .const import CONF_PRESS_PARAMS, KIND_WINDOWS, PRESS_WAIT, SIGNAL_ADD_ENTITY
from .entity import DooferActionEntity
from .hub import Hub


async def async_setup_entry(hass: HomeAssistant, entry: ConfigEntry, async_add_entities: AddEntitiesCallback) -> None:
    hub: Hub = entry.runtime_data

    @callback
    def add(cid: str, key: str) -> None:
        async_add_entities([ActionButton(hub, cid, key)])

    entry.async_on_unload(async_dispatcher_connect(hass, SIGNAL_ADD_ENTITY.format("button"), add))


class ActionButton(DooferActionEntity, ButtonEntity):
    """Press an action on the PC.

    Available once the PC is online and has answered for the action, so its
    attributes can say whether it is approved (HA hides the attributes of
    an unavailable entity); a press of one that is not approved, or that
    needs values it doesn't have, fails with a message saying so.
    """

    def __init__(self, hub: Hub, cid: str, key: str) -> None:
        super().__init__(hub, cid, key)
        self._attr_unique_id = f"{cid}_{key}_button"

    @property
    def icon(self) -> str | None:
        return {
            "power": "mdi:power",
            "volume": "mdi:volume-high",
            "open": "mdi:open-in-app",
            "info": "mdi:information-outline",
            "script": "mdi:script-text-outline",
            "keys": "mdi:keyboard-outline",
            "windows": "mdi:dock-window",
        }.get(self.config.get("kind", ""))

    def _needs_values(self) -> bool:
        if self.config.get("kind") == KIND_WINDOWS:  # which window: chosen at each press
            return True
        return bool(self.config.get("params")) and not self.config.get(CONF_PRESS_PARAMS)

    @property
    def available(self) -> bool:
        a = self.computer.actions.get(self.key)
        return bool(self.config) and self.computer.online and a is not None and a.state is not None

    @property
    def extra_state_attributes(self) -> dict[str, Any]:
        a = self.computer.actions.get(self.key)
        last = (a.last if a else None) or {}
        state = a.state if a and a.state else "unknown"
        attrs: dict[str, Any] = {
            "key": self.key,
            "state": state,
            "approval": {
                "approved": "approved on the PC",
                "pending": "waiting for approval on the PC",
                "invalid": "invalid",
            }.get(state, "the PC has not answered yet"),
            "fingerprint": a.fingerprint if a else None,
            "last_status": last.get("status"),
            "last_output": last.get("output") or last.get("error"),
        }
        # For programs that draw keys of their own (the Doofer deck).
        attrs.update(
            {
                "doofer_computer": self.cid,
                "computer_name": self.computer.name,
                "action_name": self.name,
                "kind": self.config.get("kind"),
                "power": self.config.get("kind") == "power",
                "params": self.config.get("params") or [],
                "needs_values": self._needs_values(),
                "look": {**(self.config.get("look") or {}), "position": self.hub.position(self.cid, self.key)},
            }
        )
        if a and a.error:
            attrs["error"] = a.error
        if self._needs_values():
            attrs["needs"] = "values: use its slider or doofer.run, or set a level for the button"
        return attrs

    async def async_press(self) -> None:
        if self.config.get("kind") == KIND_WINDOWS:
            raise HomeAssistantError(f"{self.name} brings a window to the front: press it with doofer.run and a window from its sensor.")
        if self._needs_values():
            raise HomeAssistantError(f"{self.name} needs a value: use its slider or doofer.run, or set a level for the button (Reconfigure; press_params in YAML).")
        run = await self.hub.async_run(self.cid, self.key, self.config.get(CONF_PRESS_PARAMS), PRESS_WAIT)
        if run["status"] == "timeout":
            raise HomeAssistantError(f"{self.name}: no answer from the PC in time.")
        if run["status"] != "ok":
            raise HomeAssistantError(f"{self.name}: {run['error'] or 'failed'}")
