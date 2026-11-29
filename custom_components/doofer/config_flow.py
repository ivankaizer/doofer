"""Config flow: one Doofer entry, on top of HA's MQTT integration."""

from __future__ import annotations

from typing import Any

from homeassistant.config_entries import ConfigFlow, ConfigFlowResult

from .const import DOMAIN


class DooferConfigFlow(ConfigFlow, domain=DOMAIN):
    """Add Doofer. There is nothing to ask: PCs come from MQTT, actions from YAML."""

    VERSION = 1

    async def async_step_user(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        await self.async_set_unique_id(DOMAIN)
        self._abort_if_unique_id_configured()
        if "mqtt" not in self.hass.config.components:
            return self.async_abort(reason="mqtt_required")
        if user_input is None:
            return self.async_show_form(step_id="user")
        return self.async_create_entry(title="Doofer", data={})

    async def async_step_import(self, import_data: dict[str, Any]) -> ConfigFlowResult:
        await self.async_set_unique_id(DOMAIN)
        self._abort_if_unique_id_configured()
        return self.async_create_entry(title="Doofer", data={})
