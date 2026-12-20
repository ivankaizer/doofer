<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="brand/dark_logo@2x.png">
    <img src="brand/logo@2x.png" alt="Doofer" height="96">
  </picture>
</p>

# Doofer

Your PCs as Home Assistant devices, with one rule that no one else can
bend: **Home Assistant proposes, the PC decides.**

Add an action in Home Assistant (sleep, volume, open a link, press
keys, run a script, read the CPU temperature, take a screenshot). The PC
shows it to you once, with everything it will do and a fingerprint, and runs
it only after you approve that exact version there. Change one character in
HA and it waits for approval again. A compromised Home Assistant or MQTT
broker can press the buttons you approved, and nothing else.

Two parts:

- **The agent** (`cmd/agent`, `internal/agent`): one Go binary for Windows
  and Linux. It connects out to your MQTT broker (the Mosquitto add-on of
  Home Assistant), listens on no port, and keeps the approvals on the PC.
- **The integration** (`custom_components/doofer`, installable from HACS):
  your PCs as devices, each action as a button, Info actions as sensors,
  screenshots as images, a `doofer.run` service that returns the result,
  and Repairs telling you what waits for approval.

The agent speaks a small protocol of its own over MQTT and knows nothing
about Home Assistant ([spec/SPEC-mqtt-link.md](spec/SPEC-mqtt-link.md),
[spec/SPEC-agent-actions.md](spec/SPEC-agent-actions.md)).

## Set up

### 1. A broker user for the PC

In Home Assistant: Settings → Add-ons → Mosquitto broker, and the MQTT
integration (if they aren't there yet). Then make a user for the PC (in the
add-on's options under `logins`, or as an HA user, which Mosquitto accepts).

### 2. The agent on the PC

Download `doofer-agent.exe` (Windows; `doofer-agent-arm64.exe` for ARM) or
`doofer-agent-linux-amd64` / `-arm64` / `-armv7` from the
[latest release](../../releases/tag/agent-latest), then link it, as your
normal user:

```powershell
# Windows PowerShell: the password is read from stdin, never from the command line
$p = Read-Host "Broker password" -AsSecureString
[Net.NetworkCredential]::new("", $p).Password | .\doofer-agent.exe link --broker mqtt://homeassistant.local:1883 --user gaming-pc
```

```sh
# Linux
read -rs -p "Broker password: " p; echo
printf '%s\n' "$p" | ./doofer-agent-linux-amd64 link --broker mqtt://homeassistant.local:1883 --user desk-pc
```

`link` checks the address and the password by connecting once, installs the
agent (`%LOCALAPPDATA%\Programs\Doofer` or `~/.local/bin`), starts it now and
at every sign-in, and prints the **computer id**. `mqtt://` is accepted only
to an address of the home network (checked again on every connect); use
`mqtts://` anywhere else, with `--ca FILE` for a broker with its own CA.
`--name` sets what the PC is called (default: its computer name).
`doofer-agent unlink` removes the PC from the broker; `doofer-agent
uninstall` removes the agent.

### 3. The integration in Home Assistant

HACS → Integrations → ⋮ → Custom repositories → this repository, category
Integration; install **Doofer** and restart Home Assistant. Settings →
Devices & services → Add integration → Doofer. Linked PCs appear by
themselves with an *Online* sensor.

### 4. Actions

Settings → Devices & services → Doofer → **Add action**: pick the PC, name
the action and choose its type; the next step asks what that type needs
(the keys, the link, the level, the script…). **Reconfigure** changes an action, the bin
deletes it. Changes apply at once.

Or write actions in YAML, which also covers parameters chosen on each press
and arguments with placeholders. YAML's and the UI's actions sit side by
side; for a key in both, YAML's wins.

```yaml
doofer:
  computers:
    - id: 3f9c0a7d1e2b4c58          # the computer id that link printed
      actions:
        sleep:
          name: Sleep
          kind: power
          mode: sleep
        volume_30:
          name: Volume 30
          kind: volume
          mode: set
          level: "{level}"
          params: [{name: level, type: int, min: 0, max: 100}]
          press_params: {level: 30}     # what the button sends
        cpu:
          name: CPU temperature
          kind: info
          mode: cpu_temp
        screen:
          name: Screenshot
          kind: info
          mode: screenshot
        youtube:
          name: Open YouTube
          kind: open
          target: https://youtube.com
        fullscreen:
          name: Fullscreen
          kind: keys
          keys: f11
        windows:
          name: Windows
          kind: windows             # the Alt-Tab list, for a deck
        backup:
          name: Backup photos
          kind: script
          shell: bash
          script: |
            rsync -a "$1" /mnt/nas/photos/
          args: ["{folder}"]
          params: [{name: folder, type: enum, options: [Camera, Phone]}]
          timeout_seconds: 600
```

Reload YAML with Developer tools → YAML → Doofer (or `doofer.reload`). Each
action becomes a button; its attributes say *waiting for approval on the
PC* until you approve it, and Settings → Repairs lists what waits.

### 5. Approve on the PC

Right-click the Doofer icon in the notification area → **Approve actions**
(on Linux: `doofer-agent approve` in a terminal). Each dialog shows the
action exactly as it will run, its key and its fingerprint (the button's
attributes in HA show the same). Approvals stay on the PC.

## Actions

| Kind | What it does | Windows | Linux |
| --- | --- | --- | --- |
| `open` | App, file or URL with optional `args`; or a link given each time (`target: "{url}"`, a `url` parameter) | `ShellExecute` | `xdg-open` or the program |
| `volume` | `mode: set` with `level` (fixed or `{level}`), or `toggle_mute` | volume keys (2 % steps) | `wpctl`, `pactl` or `amixer` |
| `info` | `cpu_temp`, `system`, `diagnostics`, `screenshot` (all monitors) or `screenshot_main` | WMI, Win32, GDI | hwmon, `/proc`, `grim`/`scrot`/`import` |
| `script` | `bash`, `sh`, `powershell` or `pwsh`; `script` plus `args` | `powershell.exe -File`, `pwsh`, Git Bash | `sh`, `bash`, `pwsh` |
| `keys` | A combination like `alt+tab`, `ctrl+shift+esc`, `playpause` | `keybd_event` | `wtype` or `xdotool` |
| `power` | `sleep`, `reboot`, `shutdown`; reports success before acting | `shutdown.exe`, `SetSuspendState` | `systemctl` |
| `windows` | The first 8 windows of the Alt-Tab list (titles, apps, icons) while approved; a press (`params: {window: <id>}`) brings a listed one to the front, also past Windows' foreground lock | `EnumWindows`, `SetForegroundWindow` with fallbacks | not supported |

Parameters are typed (`int` with `min`/`max`, `enum` with `options`, `url`),
checked against the approved schema on the PC, and only ever substituted as
whole arguments (`"{level}"`), never into a shell string. A `url` is a plain
`http`/`https` web address and nothing else. Scripts run as an argv array
from a private temp file, with their time limit killing the whole process
tree.

## In Home Assistant

- **Buttons** press an action; a refusal or a failure shows as an error.
  Put power actions behind a card's `confirmation:`.
- **`doofer.run`** presses from automations and returns the run:

  ```yaml
  - action: doofer.run
    data: {computer: 3f9c0a7d1e2b4c58, action: volume_30, params: {level: 40}}
    response_variable: run
  - if: "{{ run.status != 'ok' }}"
    then:
      - action: persistent_notification.create
        data: {message: "PC: {{ run.error }}"}
  ```

  `status` is `ok`, `failed` or `timeout` (`wait`, 10 s by default, up to 60).
- **Sliders** (`number`) set a value an action asks for on each press,
  such as a volume level: moving one presses the action with it.
- **Sensors** show the last answer of Info actions; **images** the last
  screenshot. A window switcher's sensor lists its windows, with icons
  served at `/api/doofer/icons/…` (HA login required).
- **Scenarios**: write an HA script that presses buttons in turn.

## Rules the code enforces

| Rule | How |
| --- | --- |
| **HA proposes, the PC decides.** | The agent hashes each definition (`action.KeyedHash`: its key and every field that affects the run) and runs a press only if that hash was approved on the PC (`approvals-broker.json`, never on the broker). A press carries the hash HA was shown; a mismatch is refused. |
| **Any edit needs a new approval.** | A changed definition has a new hash and is pending until approved; the old version stops running. Removing an action (in the UI or from YAML) makes the PC forget its approval. |
| **No queue, no late runs.** | Clean MQTT sessions; a press older than 15 s (or 15 s ahead) is refused; a repeated `run_id` runs once. |
| **Outbound only.** | The agent never listens; a test fails if any agent package contains a listener, and another if the test broker ends up in the binary. |
| **Not as administrator.** | Started elevated on Windows, the agent restarts itself with a normal-user token; on Linux it refuses root. |
| **Secrets stay put.** | The broker password is read from stdin, stored DPAPI-protected on Windows (file mode 0600 on Linux), and never logged. Plain `mqtt://` only inside the home network. |
| **Presence you can trust.** | Keep-alive 5 s and an MQTT last will: a frozen or unplugged PC shows offline within about 8 s. |

## The tray (Windows)

Blue when connected, grey when not: Approve actions, Recent runs,
Diagnostics… (a report with the connection, rights, screen state and the
end of the log), Open log, Detailed log, Check for updates, Quit. Updates
come from this repository's `agent-latest` release and are checked against
its `SHA256SUMS`.

## On a Stream Deck

[Doofer Deck](https://github.com/ivankaizer/doofer-deck) puts Home
Assistant on a Stream Deck run from a small board, laid out in Home
Assistant's UI; Doofer's actions are among the keys it offers, by PC, with
their approval shown on the key. A row of *Window* keys shows a PC's
Alt-Tab list with icons, and brings a window to the front reliably. (The deck that came with Doofer up to
0.2.x moved there.)

## Development

```sh
go test -race ./...                                   # agent (in-process MQTT broker; scripts run on Windows and Linux)
GOOS=windows go vet ./... && GOOS=linux go vet ./...
staticcheck ./...
cd tests_ha && python -m pytest -q                    # the integration (pytest-homeassistant-custom-component)
```

The design is in [spec/](spec/): the [capability map](spec/capability-map.md)
and one spec per part. CI runs all of the above (Windows for the agent's
Windows parts, hassfest and the HACS check for the integration) and, on
`main`, publishes the agents to the `agent-latest` release.

## License

MIT, see [LICENSE](LICENSE).
