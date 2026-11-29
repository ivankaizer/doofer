# Capability Map: Doofer (Click without the server)

Status: approved 29 Nov 2026; all modules implemented 29 Nov 2026 (the GitHub switches of `public-release` are the owner's)

Today a press goes phone → Click server (UI, API, Postgres) → agent, and
Home Assistant and the Stream Deck press through the server's API. The goal
is two parts only: the **agent** on the PC and **Home Assistant**. The
server, its database, the phone app, the API and its tokens go away. The
project is renamed **doofer**.

- The agent talks to an MQTT broker (Mosquitto in HA) in a protocol of its
  own and knows nothing about Home Assistant: no MQTT Discovery, no
  entities. Any client of the protocol could drive it.
- Home Assistant gets a custom integration (Python, distributed through
  HACS) that owns everything HA-side: actions written in YAML, PCs as
  devices, actions as buttons, Info as sensors, a `run` service with a
  response, Repairs for actions waiting for approval.
- The rule stays: **HA proposes, the PC decides.** Each version of an
  action runs only after it was approved on that PC (SHA-256 of its
  definition), so a compromised HA or broker can't run anything else.
- The agent still opens only outbound connections and listens on no port.
- The agent runs on Windows and Linux.

| Module id | Responsibility | Depends on |
|---|---|---|
| `mqtt-link` | The agent connects to the broker, reconnects by itself, reports online/offline through its last will, and announces the PC (id, name, platform, version). Owns the topic layout. Nothing HA-specific. | — |
| `agent-actions` | The action protocol and the agent's side of it: definitions arrive over MQTT, the PC approves each version by hash, the agent publishes which versions are approved, takes presses with parameters, runs them and reports the result (output, screenshot). Owns the protocol contract. Testable without HA (`mosquitto_pub` / `mosquitto_sub`). | `mqtt-link` |
| `ha-integration` | The Home Assistant integration (Python, HACS): actions in YAML, PCs as devices, actions as buttons (unavailable with a clear status until approved), Info as sensors, screenshots as `image`, a `run` service with a response for automations, Repairs for actions waiting for approval. | `agent-actions` |
| `linux-agent` | The agent on Linux: running actions, key presses, volume, power, screenshots, start at login, protected credential storage. | `agent-actions` |
| `deck-ha` | The Click deck takes its keys from HA and presses them through HA's API. | `ha-integration` |
| `server-removal` | Remove the server, database, UI, API, e2e test and staging deploy; remove the server stream, pairing and server runs from the agent. | `ha-integration`, `deck-ha` |
| `public-release` | Rename code and repository to doofer, make the repository public, publish the integration as a HACS repository, release agent builds on GitHub (also the agent's update source). | `server-removal`, `linux-agent` |

Build order: `mqtt-link` → `agent-actions` → `ha-integration`, `linux-agent`
(in parallel) → `deck-ha` → `server-removal` → `public-release`.

New names (topics, the integration's domain `doofer`) are used from the first
module on. Existing code is renamed only in `public-release`, once most of
it is gone.

Decided along the way:

- No migration of today's actions from the server: they are written again in YAML.
- Scenarios are not carried over: HA scripts and automations press buttons in sequence.
- Power actions ask first through HA (a card's `confirmation:`), not through the agent.
- Accounts, sign-up approval and API tokens go with the server: one owner, the one who runs HA.
