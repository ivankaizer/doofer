"""Which entities an action gets, by what it is."""

from __future__ import annotations

from typing import Any

from .const import CONF_PRESS_PARAMS, SCREENSHOT_MODES

# Platforms an action's entities are on; each entity's unique id is
# "<computer>_<key>_<platform>".
ACTION_PLATFORMS = ("button", "sensor", "image", "number")


def number_param(action: dict[str, Any]) -> dict[str, Any] | None:
    """The one whole-number value an action asks for on each press (a volume
    level), which a slider can give; None for any other action."""
    params = action.get("params") or []
    if len(params) != 1 or params[0].get("type") != "int" or action.get(CONF_PRESS_PARAMS):
        return None
    return params[0]


def wants(platform: str, action: dict[str, Any]) -> bool:
    """Whether the action has an entity on the platform."""
    info = action.get("kind") == "info"
    screenshot = info and action.get("mode") in SCREENSHOT_MODES
    return {
        "button": True,
        "sensor": info and not screenshot,
        "image": screenshot,
        "number": number_param(action) is not None,
    }[platform]
