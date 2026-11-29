"""Config flow: one Doofer entry on top of HA's MQTT integration, and a
subentry for each action made in the UI (spec/SPEC-ha-actions-ui.md)."""

from __future__ import annotations

import re
from typing import Any

import voluptuous as vol

from homeassistant.config_entries import (
    ConfigEntry,
    ConfigEntryState,
    ConfigFlow,
    ConfigFlowResult,
    ConfigSubentryFlow,
    SubentryFlowResult,
)
from homeassistant.core import callback
from homeassistant.helpers.selector import (
    NumberSelector,
    NumberSelectorConfig,
    NumberSelectorMode,
    SelectOptionDict,
    SelectSelector,
    SelectSelectorConfig,
    SelectSelectorMode,
    TextSelector,
    TextSelectorConfig,
)
from homeassistant.util import slugify

from .const import (
    COLORS,
    CONF_ACTIONS,
    DOMAIN,
    INFO_MODES,
    KINDS,
    POWER_MODES,
    SHELLS,
    SUBENTRY_ACTION,
    VOLUME_MODES,
)

LOOK_FIELDS = ("color", "icon", "page")
MAX_KEY = 64


class DooferConfigFlow(ConfigFlow, domain=DOMAIN):
    """Add Doofer. There is nothing to ask: PCs come from MQTT."""

    VERSION = 1

    @classmethod
    @callback
    def async_get_supported_subentry_types(cls, config_entry: ConfigEntry) -> dict[str, type[ConfigSubentryFlow]]:
        return {SUBENTRY_ACTION: ActionFlow}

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


def _select(options: list[str] | list[SelectOptionDict], key: str | None = None, *, dropdown: bool = True) -> SelectSelector:
    config = SelectSelectorConfig(
        options=options,
        mode=SelectSelectorMode.DROPDOWN if dropdown else SelectSelectorMode.LIST,
    )
    if key:
        config["translation_key"] = key
    return SelectSelector(config)


def _number(lo: int, hi: int) -> NumberSelector:
    return NumberSelector(NumberSelectorConfig(min=lo, max=hi, step=1, mode=NumberSelectorMode.BOX))


def details_schema(kind: str) -> vol.Schema:
    """The second step: what this kind of action needs, then its look."""
    fields: dict[Any, Any] = {}
    if kind == "keys":
        fields[vol.Required("keys")] = TextSelector()
    elif kind == "open":
        fields[vol.Required("target")] = TextSelector()
        fields[vol.Optional("args")] = TextSelector(TextSelectorConfig(multiple=True))
    elif kind == "volume":
        fields[vol.Required("mode", default="set")] = _select(list(VOLUME_MODES), "volume_mode", dropdown=False)
        fields[vol.Optional("level")] = _number(0, 100)
        fields[vol.Optional("press_level")] = _number(0, 100)
    elif kind == "power":
        fields[vol.Required("mode")] = _select(list(POWER_MODES), "power_mode", dropdown=False)
    elif kind == "info":
        fields[vol.Required("mode")] = _select(list(INFO_MODES), "info_mode", dropdown=False)
    elif kind == "script":
        fields[vol.Required("shell")] = _select(list(SHELLS), "shell")
        fields[vol.Required("script")] = TextSelector(TextSelectorConfig(multiline=True))
        fields[vol.Optional("timeout_seconds", default=30)] = _number(1, 600)
    fields[vol.Optional("color")] = _select(list(COLORS), "color")
    fields[vol.Optional("icon")] = TextSelector()
    fields[vol.Optional("page")] = TextSelector()
    return vol.Schema(fields)


def build_action(name: str, kind: str, inp: dict[str, Any]) -> tuple[dict[str, Any], dict[str, str]]:
    """Turn the form into an action as YAML would have it, or say what is wrong."""
    action: dict[str, Any] = {"name": name, "kind": kind}
    errors: dict[str, str] = {}

    def text(field: str) -> str:
        return str(inp.get(field) or "").strip()

    if kind == "keys":
        keys = "".join(text("keys").split())
        if not keys:
            errors["keys"] = "required"
        action["keys"] = keys
    elif kind == "open":
        target = text("target")
        if not target:
            errors["target"] = "required"
        action["target"] = target
        args = [str(a) for a in inp.get("args") or [] if str(a).strip()]
        if args:
            action["args"] = args
    elif kind == "volume":
        action["mode"] = inp.get("mode") or "set"
        if action["mode"] == "set":
            level = inp.get("level")
            if level in (None, ""):
                # Chosen on each press: through doofer.run or a deck.
                action["level"] = "{level}"
                action["params"] = [{"name": "level", "type": "int", "min": 0, "max": 100}]
                press = inp.get("press_level")
                if press not in (None, ""):
                    # What the button (and a deck) presses with; a slider
                    # sets any other level.
                    action["press_params"] = {"level": int(float(press))}
            else:
                n = int(float(level))
                if not 0 <= n <= 100:
                    errors["level"] = "level_range"
                action["level"] = str(n)
    elif kind in ("power", "info"):
        action["mode"] = inp.get("mode")
        if not action["mode"]:
            errors["mode"] = "required"
    elif kind == "script":
        action["shell"] = inp.get("shell")
        script = str(inp.get("script") or "").replace("\r\n", "\n").replace("\r", "\n")
        if not script.strip():
            errors["script"] = "required"
        action["script"] = script
        action["timeout_seconds"] = int(float(inp.get("timeout_seconds") or 30))
    look = {f: text(f) for f in LOOK_FIELDS if text(f)}
    if look:
        action["look"] = look
    return action, errors


def form_values(action: dict[str, Any]) -> dict[str, Any]:
    """An action's fields as the second step shows them, to change it."""
    values = {k: v for k, v in action.items() if k in ("keys", "target", "args", "mode", "shell", "script", "timeout_seconds")}
    level = action.get("level")
    if level is not None and str(level).isdigit():
        values["level"] = int(level)
    press = (action.get("press_params") or {}).get("level")
    if isinstance(press, (int, float)):
        values["press_level"] = int(press)
    values.update(action.get("look") or {})
    return values


def new_key(name: str, taken: set[str]) -> str:
    """A key made from the name: a-z, 0-9 and _, unique among taken."""
    # slugify says "unknown" for a name with no letters or digits.
    base = re.sub(r"[^a-z0-9_]", "", slugify(name)) if any(ch.isalnum() for ch in name) else ""
    base = base or "action"
    base = base[: MAX_KEY - 4]
    key, n = base, 2
    while key in taken:
        key, n = f"{base}_{n}", n + 1
    return key


class ActionFlow(ConfigSubentryFlow):
    """Add or change one action of a PC."""

    def __init__(self) -> None:
        self._computer = ""
        self._name = ""
        self._kind = ""
        self._current: dict[str, Any] = {}  # the action being changed

    def _hub(self):
        entry = self._get_entry()
        if entry.state is not ConfigEntryState.LOADED:
            return None
        return entry.runtime_data

    def _taken_keys(self, cid: str) -> set[str]:
        entry = self._get_entry()
        taken: set[str] = set()
        for c in self.hass.data.get(DOMAIN, {}).get("yaml", []):
            if c.get("id") == cid:
                taken.update((c.get(CONF_ACTIONS) or {}).keys())
        for sub in entry.subentries.values():
            if sub.subentry_type == SUBENTRY_ACTION and sub.data.get("computer") == cid:
                taken.add(sub.data.get("key"))
        return taken

    def _first_schema(self, computers: dict[str, str] | None) -> vol.Schema:
        fields: dict[Any, Any] = {}
        if computers is not None:
            options = [SelectOptionDict(value=cid, label=name) for cid, name in computers.items()]
            fields[vol.Required("computer", default=next(iter(computers)))] = _select(options)
        fields[vol.Required("name")] = TextSelector()
        fields[vol.Required("kind")] = _select(list(KINDS), "kind", dropdown=False)
        return vol.Schema(fields)

    async def async_step_user(self, user_input: dict[str, Any] | None = None) -> SubentryFlowResult:
        """First step of a new action: the PC, the name and the type."""
        hub = self._hub()
        if hub is None:
            return self.async_abort(reason="not_loaded")
        computers = {cid: c.name for cid, c in hub.computers.items() if c.info}
        if not computers:
            return self.async_abort(reason="no_computers")
        errors: dict[str, str] = {}
        if user_input is not None:
            name = str(user_input.get("name") or "").strip()
            if not name:
                errors["name"] = "required"
            elif user_input.get("computer") not in computers:
                errors["computer"] = "unknown_computer"
            else:
                self._computer, self._name, self._kind = user_input["computer"], name, user_input["kind"]
                return await self._details(None)
        schema = self.add_suggested_values_to_schema(self._first_schema(computers), user_input or {})
        return self.async_show_form(step_id="user", data_schema=schema, errors=errors)

    async def async_step_reconfigure(self, user_input: dict[str, Any] | None = None) -> SubentryFlowResult:
        """First step of a change: the name and the type (the PC stays)."""
        sub = self._get_reconfigure_subentry()
        self._computer = sub.data["computer"]
        self._current = dict(sub.data.get("action") or {})
        errors: dict[str, str] = {}
        if user_input is not None:
            name = str(user_input.get("name") or "").strip()
            if not name:
                errors["name"] = "required"
            else:
                self._name, self._kind = name, user_input["kind"]
                return await self._details(None)
        suggested = user_input or {"name": self._current.get("name", ""), "kind": self._current.get("kind")}
        schema = self.add_suggested_values_to_schema(self._first_schema(None), suggested)
        return self.async_show_form(step_id="reconfigure", data_schema=schema, errors=errors)

    async def _details(self, user_input: dict[str, Any] | None) -> SubentryFlowResult:
        kind = self._kind
        errors: dict[str, str] = {}
        if user_input is not None:
            action, errors = build_action(self._name, kind, user_input)
            if not errors:
                return self._finish(action)
        if user_input is not None:
            suggested = user_input
        elif self._current.get("kind") == kind:
            suggested = form_values(self._current)
        else:
            suggested = {}
        schema = self.add_suggested_values_to_schema(details_schema(kind), suggested)
        return self.async_show_form(
            step_id=kind, data_schema=schema, errors=errors, description_placeholders={"name": self._name}
        )

    def _finish(self, action: dict[str, Any]) -> SubentryFlowResult:
        if self.source == "reconfigure":
            sub = self._get_reconfigure_subentry()
            return self.async_update_and_abort(
                self._get_entry(), sub, title=self._name, data={**sub.data, "action": action}
            )
        key = new_key(self._name, self._taken_keys(self._computer))
        return self.async_create_entry(
            title=self._name,
            data={"computer": self._computer, "key": key, "action": action},
            unique_id=f"{self._computer}_{key}",
        )

    async def async_step_keys(self, user_input: dict[str, Any] | None = None) -> SubentryFlowResult:
        return await self._details(user_input)

    async def async_step_open(self, user_input: dict[str, Any] | None = None) -> SubentryFlowResult:
        return await self._details(user_input)

    async def async_step_volume(self, user_input: dict[str, Any] | None = None) -> SubentryFlowResult:
        return await self._details(user_input)

    async def async_step_power(self, user_input: dict[str, Any] | None = None) -> SubentryFlowResult:
        return await self._details(user_input)

    async def async_step_info(self, user_input: dict[str, Any] | None = None) -> SubentryFlowResult:
        return await self._details(user_input)

    async def async_step_script(self, user_input: dict[str, Any] | None = None) -> SubentryFlowResult:
        return await self._details(user_input)
