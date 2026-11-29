# Spec: ha-integration — V2

Status: approved 29 Nov 2026 (decided by the agent under the owner's standing instruction to decide)

Module `ha-integration` of [the capability map](capability-map.md). Speaks the
protocol of [`mqtt-link`](SPEC-mqtt-link.md) and
[`agent-actions`](SPEC-agent-actions.md); the agent knows nothing about it.

V2: actions are also made in the UI, one config subentry each, beside YAML
([`ha-actions-ui`](SPEC-ha-actions-ui.md)).

## Objective

A Home Assistant integration, `doofer`, installable from HACS. The owner
writes the actions for each PC in YAML. The integration proposes them to
the PC, shows each PC as a device, and lets dashboards, automations and
scripts press approved actions and read their results.

1. Install from HACS, add **Doofer** under Settings → Devices & services
   (one entry; it uses HA's MQTT integration and its broker).
2. Every PC linked to the broker appears as a device on its own, with an
   *Online* sensor, from its `info` topic.
3. In `configuration.yaml`, list actions under the PC's id. After a YAML
   reload (or a restart) the integration publishes them; they appear as
   buttons whose `approval` attribute says *waiting for approval on the PC* until approved there.
4. A press runs the action; the button shows an error when the PC refuses
   or the run fails. `doofer.run` does the same from automations and
   returns the run (status, output, exit code).
5. An Info action is also a sensor (its last answer); a screenshot action
   also an image entity (its last screenshot).
6. Settings → Repairs says when actions wait for approval on a PC, or are
   invalid, and why.

## YAML

```yaml
doofer:
  computers:
    - id: 3f9c0a7d1e2b4c58          # from `click-agent link` (also on the device page)
      actions:
        sleep:
          name: Sleep
          kind: power
          mode: sleep
        volume_30:
          name: Volume 30
          kind: volume
          mode: set
          level: "30"
        volume:
          name: Volume
          kind: volume
          mode: set
          level: "{level}"
          params:
            - {name: level, type: int, min: 0, max: 100}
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
```

- Keys and fields are the protocol's (`agent-actions`); `timeout_seconds`
  defaults to 30 (10 for power, 20 for screenshots), as the dashboard did.
- The integration checks shapes (types, key names); the agent does the
  full validation and an invalid action shows its error in Repairs and on
  the entity.
- Keys published for a PC earlier but no longer in YAML are removed from
  the broker (empty retained definition), so the PC forgets them and
  their approvals.
- `doofer.reload` (and Developer tools → YAML → Doofer) reloads it.

## Entities

Per PC (device: name from `info`, model "doofer agent", sw_version, the id as serial):

| Entity | Notes |
|---|---|
| `binary_sensor` Online | `connectivity`, from `status` |
| `button` per action | available while the PC is online and has answered for the action (HA hides attributes of unavailable entities); a press of one not `approved`, or needing values it lacks, fails with a message; attributes: `key`, `state` (approved/pending/invalid), `fingerprint`, `error`, `last_status`, `last_output` |
| `sensor` per Info action (not screenshots) | state: the first line of the last answer (max 255 chars); attributes: `output`, `finished_at` |
| `image` per screenshot action | the last screenshot |

A button with parameters needs values: it uses the action's YAML
`press_params` (e.g. `{level: 30}`) when given; otherwise a press says to
use `doofer.run`.

## Service

`doofer.run` — `computer` (id), `action` (key), optional `params` (map),
optional `wait` (seconds, default 10, max 60). Returns `{run_id, status,
output, error, exit_code, image}`; `status` is `ok`, `failed` or
`timeout` when the PC said nothing within `wait`. Refused or failed runs
are returned, not raised, so automations can branch on them.

## Tech Stack, Commands

- Python 3.13, Home Assistant 2025.x API: config entry (single), `mqtt`
  dependency (`homeassistant.components.mqtt.async_subscribe` /
  `async_publish`), entity platforms `binary_sensor`, `button`, `sensor`,
  `image`, `issue_registry`, `SupportsResponse.OPTIONAL`.
- Tests: `pytest-homeassistant-custom-component` with its MQTT mock.

```sh
python -m pytest tests_ha -q            # from the repository root
```

## Project Structure

```
custom_components/doofer/        → the integration (HACS layout)
  __init__.py                    → YAML schema, setup, publishing definitions, the run service
  hub.py                         → MQTT subscriptions, state per PC and action, presses and results
  binary_sensor.py button.py sensor.py image.py entity.py
  config_flow.py manifest.json services.yaml strings.json translations/en.json
hacs.json                        → HACS metadata (repository root)
tests_ha/                        → pytest tests with HA's MQTT mock
```

## Testing Strategy

With HA's MQTT mock (messages fired in, publishes asserted):

- An `info` + `status` makes a device with an Online sensor; `offline` turns it off.
- YAML actions are published retained with the right JSON; a key on the broker but not in YAML is cleared.
- `state` messages drive availability and attributes; pending/invalid raise a Repairs issue, which goes away when all are approved.
- A button press publishes a press with the key, the hash from `state` and a fresh `sent_at`; a `failed` result raises an error.
- `doofer.run` returns the result; `timeout` when nothing comes.
- `last` of an Info action sets the sensor; a screenshot's image bytes set the image entity.
- YAML errors (bad key, bad id) are rejected by the schema.

## Boundaries

- **Always**: the agent stays the judge; the integration never computes or stores approvals.
- **Never**: MQTT Discovery (entities are the integration's own); secrets in YAML other than through `!secret`.

## Success Criteria

1. The tests above pass.
2. `hacs.json` and the manifest pass HACS's structure rules (`custom_components/doofer`, `manifest.json` with `domain`, `name`, `version`, `codeowners`, `documentation`, `issue_tracker`, `dependencies: [mqtt]`, `config_flow: true`, `iot_class: local_push`).
3. Nothing in the agent changes for it.

## Out of Scope (Deferred)

- Setting up the PC's broker user from HA.
- Number/select entities for parameters (use `doofer.run` or `press_params`).
- Actions defined in the UI instead of YAML.
- Translations other than English.
