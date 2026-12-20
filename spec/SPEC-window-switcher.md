# Spec: window-switcher — V1

Status: implemented 20 Dec 2026 (v0.4.0)

Builds on [`agent-actions`](SPEC-agent-actions.md),
[`ha-integration`](SPEC-ha-integration.md) and
[`ha-actions-ui`](SPEC-ha-actions-ui.md). The keys on the deck are
[Doofer Deck](https://github.com/ivankaizer/doofer-deck)'s
(`spec/SPEC-deck-windows.md` there).

## Objective

Windows often refuses to switch windows properly: Alt-Tab to another window
and the previous one stays in front, or the new one only flashes in the
taskbar. Doofer gets a window switcher of its own. It lists the first
windows of the PC's Alt-Tab list with their icons, and a press brings one
of them to the front. Each step is checked, with workarounds for Windows'
foreground lock. On a Stream Deck (Doofer Deck), a row of window keys shows
the first four, for example the bottom row under the actions.

## The action

A new kind, approved on the PC like every other:

```yaml
windows:
  name: Windows
  kind: windows
```

No other fields, no parameters. In the UI it is the type *Window switcher*,
which asks for nothing more. The approval dialog says that the titles,
app names and icons of the first 8 windows of the Alt-Tab list go to the
controller while it is approved, and that a press brings one of them to
the front.

A press carries one value, `window`: the id the agent listed the window
under (its handle, in decimal). The agent runs it only if, at that moment,
the window is in the Alt-Tab list (so never a hidden window, nor one the
controller was never shown).

## The protocol

Two topics under `doofer/<id>/`, written by the agent:

| Topic | Retained | Payload |
| --- | --- | --- |
| `windows` | yes | `{"windows": [{"id", "title", "app", "icon"}]}`, at most 8, in Alt-Tab order (the window in front first); empty when no windows action is approved |
| `icons/<icon>` | yes | an icon, PNG; `<icon>` is the first 16 hex characters of its SHA-256 |

- The agent looks every 0.7 s and publishes `windows` only when it changed;
  an icon once per connection.
- No approved windows action (none, pending, invalid, removed): `windows`
  is cleared, also a list a former run of the agent left behind.
- `info.features` gains `"windows"`.

## On Windows

- **The list**: top-level windows in Z-order (EnumWindows), as Alt-Tab
  filters them: visible, not cloaked (another virtual desktop, a suspended
  app), not a tool window unless it is an app window, the last active popup
  of its root owner, with a title; not the desktop or the taskbar.
- **App**: the program's file name; for a UWP app, the app behind
  ApplicationFrameHost.
- **Icon**: the window's own (WM_GETICON big), its class's, or its
  program's, as a PNG with its transparency.
- **To the front**, each step checked with GetForegroundWindow: restore if
  minimized; SetForegroundWindow; the same attached to the input of the
  foreground thread; after two taps of Alt (the agent then sent the last
  input, which lifts the lock; two so no menu stays active) attached again;
  last SwitchToThisWindow. If none worked, the run fails and says so.
- Linux: not supported; a press fails with that message and nothing is
  listed.

## Home Assistant

- A sensor per windows action: state is how many windows are listed;
  attributes `doofer_computer`, `doofer_windows: true`, `computer_name`,
  `key`, `state` (approval) and `windows` (each with `icon` as a URL).
  `windows` is kept out of the recorder (titles change all the time and
  can be private).
- `GET /api/doofer/icons/<computer>/<icon>`: the PNG, with HA's
  authentication. An icon whose bytes don't match its id is dropped.
- The button of a windows action can't be pressed alone (`needs_values`);
  a press is `doofer.run` with `params: {window: <id>}`.

## On a Stream Deck

Doofer Deck has a *Window* key: a PC and a place (1–8) in its list. It
reads the sensor above, wakes its board when the list changes, and draws
the window's icon (fetched from the icon view with the board's token) and
title. A press is `doofer.run` with the id the key showed, so a window that
moved or closed is never swapped for another. *Fill from Doofer* leaves the
switcher's button out.

## Testing

- Agent: the list is published only while approved, follows the desktop,
  is cleared on removal; icons on `icons/<id>`; a press focuses only a
  listed window; bad values are refused before anything runs; a failed
  focus fails the run (the desktop is faked, so it runs on Linux too).
- Integration: the sensor's attributes, icons over HTTP (auth required, a
  mismatching icon dropped), the button explains itself, a press through
  `doofer.run`.
- UI: the *Window switcher* type is created with nothing more to ask.

## Out of scope

- Linux (X11/Wayland window lists).
- More than 8 windows.
