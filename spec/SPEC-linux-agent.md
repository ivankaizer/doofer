# Spec: linux-agent — V1

Status: implemented 29 Nov 2026 (decided by the agent under the owner's standing instruction to decide)

Module `linux-agent` of [the capability map](capability-map.md). The agent was
Linux-capable before (removed in 2acd64a, "Make the agent Windows-only");
this brings it back on today's platform interface and for the broker link.

## Objective

The same agent binary runs on a Linux desktop: it links to the broker,
announces the PC, takes actions, gets them approved on the PC and runs them.

## What the Linux platform does

| Concern | Linux |
|---|---|
| Data | `$XDG_STATE_HOME/click` (`~/.local/state/click`), 0700 |
| Install | `~/.local/bin/click-agent` |
| Start at login | XDG autostart entry `~/.config/autostart/click-agent.desktop` (the graphical session, where keys and apps work) |
| Secrets | no DPAPI: protected by file mode (0600 in a 0700 directory), like an SSH key |
| One instance | `flock` on `agent.lock` with the PID; `stop` sends SIGTERM |
| Root | refused (`ErrElevated`); no relaunch |
| Dialogs | the terminal: `approve` asks on `/dev/tty`, only `yes` approves |
| Tray | none (desktops differ too much); `click-agent approve` in a terminal |
| Open | `xdg-open` for URLs and files, the program itself otherwise |
| Volume | `wpctl`, else `pactl`, else `amixer` |
| Power | `systemctl poweroff / reboot / suspend` (reported before acting) |
| Keys | `wtype` on Wayland, else `xdotool` on X11 (X11 keysym names back in `action.KeyTable`) |
| Info | hwmon / thermal zones for the CPU temperature; `/proc` and `statfs` for the summary |
| Screenshot | `grim` on Wayland, else `gnome-screenshot`, `scrot` or ImageMagick `import`; PNG re-encoded as on Windows. "Main monitor only" takes the whole screen. |
| Scripts | `sh`, `bash`; `pwsh` for both PowerShell shells |
| Diagnostics | rights, session type and display |

## Testing

- Unit tests of the plans (power, volume, keys, open, scripts, screenshots,
  CPU temperature from a fake `/sys`, the summary) run on Linux only.
- The agent tests that really run scripts now run on Linux too.
- Checked on real Linux: the agent, link and action tests cross-compiled for
  armv7 and run on the Orange Pi (Armbian), all passing.
- CI: an `agent-linux` job runs the agent tests on Linux and builds
  `click-agent-linux-amd64`, `-arm64` and `-armv7`.

## Out of Scope (Deferred)

- A tray icon on Linux (StatusNotifierItem) and graphical approval dialogs.
- A keyring (Secret Service) for the broker password.
- macOS.
