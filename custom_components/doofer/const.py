"""Constants of the Doofer integration."""

from __future__ import annotations

DOMAIN = "doofer"
PREFIX = "doofer"
PROTOCOL = 1

CONF_COMPUTERS = "computers"
CONF_ACTIONS = "actions"
CONF_PRESS_PARAMS = "press_params"

# The config subentry type of an action made in the UI.
SUBENTRY_ACTION = "action"

SERVICE_RUN = "run"
SERVICE_RELOAD = "reload"

STATE_APPROVED = "approved"
STATE_PENDING = "pending"
STATE_INVALID = "invalid"

# How long a button press waits for the PC's answer.
PRESS_WAIT = 10.0
MAX_WAIT = 60.0

SIGNAL_COMPUTER = "doofer_computer_{}"  # .format(computer id): something changed
SIGNAL_NEW_COMPUTER = "doofer_new_computer"
SIGNAL_ADD_ENTITY = "doofer_add_{}"  # .format(platform), with (computer id, key)

# Kinds and modes, as the agent knows them (internal/action).
KINDS = ("open", "volume", "power", "info", "script", "keys")
SCREENSHOT_MODES = ("screenshot", "screenshot_main")
VOLUME_MODES = ("set", "toggle_mute")
POWER_MODES = ("shutdown", "reboot", "sleep")
INFO_MODES = ("screenshot", "screenshot_main", "cpu_temp", "system", "diagnostics")
SHELLS = ("powershell", "pwsh", "bash", "sh")

# Colours of a key on the Doofer deck.
COLORS = ("red", "orange", "yellow", "green", "teal", "blue", "purple", "pink")
