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
SIGNAL_WINDOWS = "doofer_windows_{}"  # .format(computer id): the Alt-Tab list changed

# Kinds and modes, as the agent knows them (internal/action).
KINDS = ("open", "volume", "power", "info", "script", "keys", "windows")
KIND_WINDOWS = "windows"
WINDOW_PARAM = "window"  # the value a press of a windows action carries

# The window switcher: how many windows the agent lists at most, and where
# their icons are served (GET, with Home Assistant's authentication).
MAX_WINDOWS = 8
ICON_URL = "/api/doofer/icons/{computer}/{icon}"
MAX_ICONS = 128  # icons kept per PC
SCREENSHOT_MODES = ("screenshot", "screenshot_main")
VOLUME_MODES = ("set", "toggle_mute")
POWER_MODES = ("shutdown", "reboot", "sleep")
INFO_MODES = ("screenshot", "screenshot_main", "cpu_temp", "system", "diagnostics")
SHELLS = ("powershell", "pwsh", "bash", "sh")

# Colours of a key on the Doofer deck.
COLORS = ("red", "orange", "yellow", "green", "teal", "blue", "purple", "pink")
