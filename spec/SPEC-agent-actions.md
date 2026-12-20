# Spec: agent-actions — V1

Status: approved 29 Nov 2026 (decided by the agent under the owner's standing instruction to decide)

Module `agent-actions` of [the capability map](capability-map.md). Builds on
[`mqtt-link`](SPEC-mqtt-link.md).

## Objective

A controller (later the Home Assistant integration; for now anything that
can publish to the broker) proposes actions to a PC over the broker and
presses them. The PC decides: an action runs only if exactly that version
was approved on the PC. This module is the protocol and the agent's side
of it. It knows nothing about Home Assistant.

1. The controller publishes an action's definition under a key (`sleep`,
   `volume`, `open_youtube`).
2. The agent checks it, hashes it, and says whether this version is
   approved, pending or invalid.
3. The person at the PC approves pending versions (`click-agent approve`,
   or Approve actions in the tray): the same dialogs as today, with the
   full description and a fingerprint.
4. The controller presses an approved action, with parameter values. The
   agent runs it and reports `running`, then `ok` or `failed` with the
   output (and a screenshot as an image).

## The protocol (this module's contract)

Under `doofer/<id>/`. `<key>` is 1–64 characters of `a-z`, `0-9` and `_`.
Every JSON payload is UTF-8. Unknown fields are ignored.

| Topic | Retained | Writer | Payload |
|---|---|---|---|
| `actions/<key>/definition` | yes | controller | the definition, below; an empty payload removes the action |
| `actions/<key>/state` | yes | agent | `{"state", "hash", "fingerprint", "error"}` |
| `actions/<key>/last` | yes | agent | the last finished run of this action (as `runs/<run_id>`, without the image) |
| `run` | no | controller | a press, below |
| `runs/<run_id>` | no | agent | the run: `running`, then `ok` or `failed` |
| `runs/<run_id>/image` | no | agent | the run's JPEG, raw bytes, sent before the final `ok` |
| `windows` | yes | agent | the Alt-Tab list while a `windows` action is approved ([window-switcher](SPEC-window-switcher.md)) |
| `icons/<icon>` | yes | agent | an icon of that list, PNG |

**Definition** — the fields of today's `action.Definition` except
`action_id` and `version` (the key and the hash take their place):

```json
{"name": "Volume", "kind": "volume", "mode": "set", "level": "{level}",
 "params": [{"name": "level", "type": "int", "min": 0, "max": 100}], "timeout_seconds": 10}
```

Kinds, modes, shells, parameters and limits are exactly those of
`action.Definition.Validate` (open, volume, info, script, keys, power). At
most 64 actions per PC; a definition payload of at most 96 KiB.

**Hash** — `SHA-256("doofer action v1\n" + key + "\n" + canonical JSON of
the definition)`, computed by the agent only (`action.KeyedHash`). The
controller never computes it: it reads it from `state` and sends it back
with a press. The fingerprint is the first 12 hex characters in groups of
four (`1a2b-3c4d-5e6f`), as today.

**State** — published whenever a definition arrives or the approvals change:

- `approved`: this hash was approved on the PC; presses with it run.
- `pending`: valid, but this hash is not approved (new action or edited one).
- `invalid`: the definition fails validation; `error` says why. It can't be approved.

When a definition is removed, the agent deletes `state` and `last`
(empty retained payloads) and forgets the approval.

**Press** (`run`):

```json
{"run_id": "01JD8M3Q9X", "key": "volume", "hash": "<from state>", "params": {"level": 30}, "sent_at": 1764412800123}
```

- `run_id`: 1–64 characters of `A-Za-z0-9_-`, chosen by the controller,
  unique per press.
- `params`: values by name, a string or a number each.
- `sent_at`: Unix milliseconds when the controller sent it.

The agent runs a press only if all of these hold, and otherwise answers
`failed` with `"error": "Refused by the PC: …"`:

1. The key has a definition, it is valid, and its hash is approved here.
2. `hash` equals that hash: what the controller showed is what runs.
3. The values pass the approved schema (and a `url` arrives normalized).
4. It is fresh: `sent_at` at most 15 s old and at most 15 s ahead of the
   PC's clock (no late runs; the 15 s ahead allow for clocks a little apart).
5. Not more than 4 runs at once.

A `run_id` seen in the last 512 presses is ignored (QoS 1 may deliver twice).

**Run** (`runs/<run_id>` and `actions/<key>/last`):

```json
{"run_id": "01JD8M3Q9X", "key": "cpu", "name": "CPU temperature", "status": "ok",
 "exit_code": 0, "output": "52 °C\n", "error": "", "image": false,
 "started_at": 1764412800200, "finished_at": 1764412800900}
```

`status` is `running`, `ok` or `failed`. A power action reports `ok`
("Sent to the computer.") before it acts, as today. A screenshot run sends
the JPEG on `runs/<run_id>/image` first, then the final status with
`"image": true`. `last` never carries the image.

`info` from `mqtt-link` gets `"features": ["actions"]`.

## Approving

- `click-agent approve` on a linked PC connects to the broker under its own
  client id, reads every retained `actions/+/definition` (until 1.5 s
  pass without a new one, at most 5 s), and offers each valid one whose
  hash is not approved, one dialog at a time: `action.Describe`, the key,
  the fingerprint. A paired PC also goes through the server's actions, as
  today.
- Approvals live on the PC only: `approvals-broker.json`, key → hash. One
  approval per key; approving an edited version replaces the old one.
- The running agent notices a changed approvals file within 2 s and
  republishes the states.

## Tech Stack, Commands, Code Style

As in [mqtt-link](SPEC-mqtt-link.md): Go 1.27, paho, mochi in tests.
`go test ./internal/agent/... ./internal/action/...`, vet for Windows and
Linux, staticcheck, gofmt.

## Project Structure

```
internal/action/keyed.go            → KeyedHash, ValidKey
internal/agent/brokeractions.go     → the agent's side: definitions, states, presses, results
internal/agent/brokerapprovals.go   → approvals-broker.json; approve over the broker
internal/agent/brokeractions_test.go → against the in-process broker, with plans stubbed
```

## Testing Strategy

Against the in-process broker with a watcher as the controller, and the
executor's `planFunc` stubbed so it runs everywhere:

- Definition → `pending`; approve → `approved` within 2 s; invalid → `invalid` with the error; removed → state and last deleted, approval forgotten.
- Editing an approved definition makes it `pending`; a press with the old hash is refused.
- A press runs only when every rule holds; one test per refusal (unknown key, not approved, wrong hash, bad values, stale, from the future, too many).
- `running` then `ok`/`failed`; `last` retained; duplicate `run_id` runs once.
- A screenshot's JPEG arrives on `runs/<run_id>/image` before `ok`.
- A power action reports `ok` before acting.
- `approve` over the broker shows pending definitions only, saves the confirmed ones, and skips invalid ones.
- The no-listener and never-log-a-secret tests still pass.

## Boundaries

- **Always**: approval only on the PC; the hash covers everything that changes what runs; the press carries the hash; no queue, no late runs.
- **Ask first**: (decided myself under the owner's instruction) changes to the topic layout or payloads after this spec.
- **Never**: run a definition whose hash is not approved; accept a definition from anywhere but the broker topic of this PC; put HA concepts into the protocol.

## Success Criteria

1. With `mosquitto_pub`/`mosquitto_sub` alone (no HA), an action can be proposed, approved on the PC, pressed and its result read.
2. Every refusal rule above has a test that shows nothing ran.
3. A changed definition is never run before it is approved again.
4. The server path still works; existing tests pass.

## Out of Scope (Deferred)

- Scenarios over the broker: HA scripts do it.
- A notification on the PC when something waits for approval: the tray menu and HA Repairs show it.
- Revoking one approval on the PC (as today: remove the action, or unlink).
- Parameters that ask on the way (scenario steps): no scenarios.
