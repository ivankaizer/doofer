"""Doofer: your PCs as Home Assistant devices, with actions approved on the PC.

Actions are made in the UI (Doofer → Add action, one config subentry each)
or written in YAML under `doofer:`. The integration proposes them to each
PC over MQTT; the agent on the PC runs an action only after that exact
version was approved there.
"""

from __future__ import annotations

import logging
from typing import Any

import voluptuous as vol

from homeassistant.components import mqtt
from homeassistant.config_entries import SOURCE_IMPORT, ConfigEntry
from homeassistant.const import Platform
from homeassistant.core import HomeAssistant, ServiceCall, ServiceResponse, SupportsResponse, callback
from homeassistant.exceptions import ConfigEntryNotReady
from homeassistant.helpers import config_validation as cv, issue_registry as ir
from homeassistant.helpers.dispatcher import async_dispatcher_connect
from homeassistant.helpers.reload import async_integration_yaml_config
from homeassistant.helpers.typing import ConfigType

from .const import (
    COLORS,
    CONF_ACTIONS,
    CONF_COMPUTERS,
    CONF_PRESS_PARAMS,
    DOMAIN,
    SUBENTRY_ACTION,
    KINDS,
    MAX_WAIT,
    PRESS_WAIT,
    SERVICE_RELOAD,
    SERVICE_RUN,
    SIGNAL_COMPUTER,
    SIGNAL_NEW_COMPUTER,
    STATE_INVALID,
    STATE_PENDING,
)
from .hub import ID_RE, KEY_RE, Hub
from .views import IconView

_LOGGER = logging.getLogger(__name__)

PLATFORMS = [Platform.BINARY_SENSOR, Platform.BUTTON, Platform.IMAGE, Platform.NUMBER, Platform.SENSOR]


def _key(value: Any) -> str:
    value = cv.string(value)
    if not KEY_RE.match(value):
        raise vol.Invalid(f"action key {value!r} must be 1-64 characters of a-z, 0-9 and _")
    return value


def _computer_id(value: Any) -> str:
    value = cv.string(value).strip().lower()
    if not ID_RE.match(value):
        raise vol.Invalid(f"computer id {value!r} must be the 16 hex characters `doofer-agent link` printed")
    return value


PARAM_SCHEMA = vol.Schema(
    {
        vol.Required("name"): cv.string,
        vol.Required("type"): vol.In(["int", "enum", "url"]),
        vol.Optional("min"): vol.Coerce(int),
        vol.Optional("max"): vol.Coerce(int),
        vol.Optional("options"): [cv.string],
    }
)

# How a key looks on a deck that draws its own (the Doofer deck). Only
# appearance: it is not sent to the PC and needs no approval.
LOOK_SCHEMA = vol.Schema(
    {
        vol.Optional("color"): vol.In(COLORS),
        vol.Optional("icon"): cv.string,
        vol.Optional("page"): cv.string,
    }
)

ACTION_SCHEMA = vol.Schema(
    {
        vol.Required("name"): cv.string,
        vol.Required("kind"): vol.In(KINDS),
        vol.Optional("mode"): cv.string,
        vol.Optional("target"): cv.string,
        vol.Optional("shell"): cv.string,
        vol.Optional("script"): cv.string,
        vol.Optional("keys"): cv.string,
        vol.Optional("level"): cv.string,
        vol.Optional("args"): [cv.string],
        vol.Optional("params"): [PARAM_SCHEMA],
        vol.Optional("timeout_seconds"): vol.All(vol.Coerce(int), vol.Range(min=1, max=600)),
        vol.Optional(CONF_PRESS_PARAMS): {cv.string: vol.Any(int, float, cv.string)},
        vol.Optional("look"): LOOK_SCHEMA,
    }
)

COMPUTER_SCHEMA = vol.Schema(
    {
        vol.Required("id"): _computer_id,
        vol.Optional(CONF_ACTIONS, default={}): vol.All({_key: ACTION_SCHEMA}, vol.Length(max=64)),
    }
)

CONFIG_SCHEMA = vol.Schema(
    {DOMAIN: vol.Schema({vol.Optional(CONF_COMPUTERS, default=[]): [COMPUTER_SCHEMA]})},
    extra=vol.ALLOW_EXTRA,
)

RUN_SCHEMA = vol.Schema(
    {
        vol.Required("computer"): _computer_id,
        vol.Required("action"): _key,
        vol.Optional("params", default={}): {cv.string: vol.Any(int, float, cv.string)},
        vol.Optional("wait", default=PRESS_WAIT): vol.All(vol.Coerce(float), vol.Range(min=0.5, max=MAX_WAIT)),
    }
)


async def async_setup(hass: HomeAssistant, config: ConfigType) -> bool:
    """Keep the YAML, and add the config entry if YAML is there but no entry yet."""
    hass.data.setdefault(DOMAIN, {})["yaml"] = config.get(DOMAIN, {}).get(CONF_COMPUTERS, [])
    if DOMAIN in config and not hass.config_entries.async_entries(DOMAIN):
        hass.async_create_task(
            hass.config_entries.flow.async_init(DOMAIN, context={"source": SOURCE_IMPORT}, data={})
        )
    return True


async def async_setup_entry(hass: HomeAssistant, entry: ConfigEntry) -> bool:
    """Start the hub: subscribe, then publish the YAML actions."""
    if not await mqtt.async_wait_for_mqtt_client(hass):
        raise ConfigEntryNotReady("MQTT is not ready")
    hub = Hub(hass)
    hass.data[DOMAIN]["hub"] = hub
    entry.runtime_data = hub
    await hub.async_start()
    if not hass.data[DOMAIN].get("views"):  # views stay registered until HA stops
        hass.http.register_view(IconView(hass))
        hass.data[DOMAIN]["views"] = True
    await hass.config_entries.async_forward_entry_setups(entry, PLATFORMS)
    await hub.async_apply(configured_actions(hass, entry))
    # Adding, changing or deleting an action in the UI updates the entry.
    entry.async_on_unload(entry.add_update_listener(_async_entry_updated))

    @callback
    def watch(cid: str) -> None:
        @callback
        def changed() -> None:
            _update_issues(hass, hub, cid)

        entry.async_on_unload(async_dispatcher_connect(hass, SIGNAL_COMPUTER.format(cid), changed))
        changed()

    for cid in list(hub.computers):
        watch(cid)
    entry.async_on_unload(async_dispatcher_connect(hass, SIGNAL_NEW_COMPUTER, watch))

    async def run(call: ServiceCall) -> ServiceResponse:
        return await hub.async_run(
            call.data["computer"], call.data["action"], call.data.get("params"), call.data["wait"]
        )

    async def reload(call: ServiceCall) -> None:
        conf = await async_integration_yaml_config(hass, DOMAIN)
        computers = (conf or {}).get(DOMAIN, {}).get(CONF_COMPUTERS, [])
        hass.data[DOMAIN]["yaml"] = computers
        await hub.async_apply(configured_actions(hass, entry))

    hass.services.async_register(DOMAIN, SERVICE_RUN, run, schema=RUN_SCHEMA, supports_response=SupportsResponse.OPTIONAL)
    hass.services.async_register(DOMAIN, SERVICE_RELOAD, reload)
    return True


async def async_unload_entry(hass: HomeAssistant, entry: ConfigEntry) -> bool:
    ok = await hass.config_entries.async_unload_platforms(entry, PLATFORMS)
    hub: Hub = entry.runtime_data
    await hub.async_stop()
    hass.services.async_remove(DOMAIN, SERVICE_RUN)
    hass.services.async_remove(DOMAIN, SERVICE_RELOAD)
    hass.data[DOMAIN].pop("hub", None)
    return ok


def configured_actions(hass: HomeAssistant, entry: ConfigEntry) -> dict[str, dict[str, dict[str, Any]]]:
    """Every action, by computer id and key: YAML's first, in YAML order,
    then the UI's in the order they were added. A key in both is YAML's."""
    out: dict[str, dict[str, dict[str, Any]]] = {}
    for c in hass.data.get(DOMAIN, {}).get("yaml", []):
        out.setdefault(c["id"], {}).update(c.get(CONF_ACTIONS) or {})
    for sub in entry.subentries.values():
        if sub.subentry_type != SUBENTRY_ACTION:
            continue
        cid, key, action = sub.data.get("computer"), sub.data.get("key"), sub.data.get("action")
        if not cid or not key or not isinstance(action, dict):
            continue
        actions = out.setdefault(cid, {})
        if key in actions:
            _LOGGER.warning("Action %s of %s is in YAML and in the UI; YAML's is used", key, cid)
            continue
        actions[key] = dict(action)
    return out


async def _async_entry_updated(hass: HomeAssistant, entry: ConfigEntry) -> None:
    hub: Hub = entry.runtime_data
    await hub.async_apply(configured_actions(hass, entry))


@callback
def _update_issues(hass: HomeAssistant, hub: Hub, cid: str) -> None:
    """Say in Repairs which actions of a PC wait for approval or are invalid."""
    c = hub.computers.get(cid)
    if c is None:
        return
    wanted = hub.configured.get(cid, {})
    pending = sorted(wanted[k]["name"] for k, a in c.actions.items() if k in wanted and a.state == STATE_PENDING)
    invalid = sorted(
        f"{wanted[k]['name']}: {a.error}" for k, a in c.actions.items() if k in wanted and a.state == STATE_INVALID
    )
    for kind, items in (("pending", pending), ("invalid", invalid)):
        issue_id = f"{kind}_{cid}"
        if items:
            ir.async_create_issue(
                hass,
                DOMAIN,
                issue_id,
                is_fixable=False,
                severity=ir.IssueSeverity.WARNING,
                translation_key=kind,
                translation_placeholders={"computer": c.name, "actions": "; ".join(items)},
            )
        else:
            ir.async_delete_issue(hass, DOMAIN, issue_id)
