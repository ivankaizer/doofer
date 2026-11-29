# Spec Delta: ha-actions-ui — actions made in Home Assistant's UI

Status: implemented 29 Nov 2026 (asked for by the owner: "this all has to be typed in YAML?"; the details decided by the agent)

## Objective

Actions are added, changed and removed in Home Assistant's UI, the way
other integrations add their parts: Settings → Devices & services →
Doofer → **Add action**. YAML stays for people who want it, and for what
the form does not cover (parameters other than a volume level, arguments
with placeholders).

## Current Behavior

[`ha-integration`](SPEC-ha-integration.md): actions come only from YAML
under `doofer:`; `doofer.reload` reads it again.

## New Behavior

- Each action made in the UI is a **config subentry** of the Doofer entry
  (type `action`, HA 2025.3+). Its data is `{computer, key, action}`, where
  `action` has the same fields as an action in YAML. Its unique id is
  `<computer>_<key>`.
- **Add action** asks, in two steps:
  1. the PC (from the PCs Doofer has seen), the name and the type;
  2. what the type needs, and how the key looks on a deck:

  | Type | Fields |
  |---|---|
  | Key press | keys (`alt+tab`) |
  | Open | app, file or URL; arguments (optional) |
  | Volume | set a level or toggle mute; the level, or empty to choose it on each press |
  | Power | shut down, restart or sleep |
  | Info | screenshot (all monitors or the main one), CPU temperature, system summary, diagnostics |
  | Script | shell, the script, a time limit |
  | every type | colour, icon and page on the deck (optional) |

- The key is made from the name (`Shut down` → `shut_down`), unique among
  that PC's actions in YAML and in the UI, and never changes; renaming or
  changing an action keeps its key, its entities and its entity ids.
- **Reconfigure** on an action changes its name, type and fields (not the
  PC). **Delete** removes it: its entities go and its definition is
  cleared on the broker, as when an action leaves YAML.
- Adding, changing or deleting applies at once, with no reload: the hub
  republishes, and the PC answers with the action's approval state.
  A changed action waits for approval on the PC again, as in YAML.
- YAML and the UI merge per PC: YAML's actions first, in YAML order, then
  the UI's in the order they were added. A key in both is YAML's; the UI's
  is ignored with a warning in the log.
- The form checks what HA can (required fields, a level of 0–100, a
  script without `\r`); the PC still judges every definition, and an
  invalid one shows in Repairs as before.
- The integration's texts are in English and Russian.
- An action that asks for one whole number on each press (a volume level
  left empty) also gets a slider (`number`, 0.2.2): setting it presses the
  action with that value. Changing an action's kind adds and removes its
  sensor, image and slider to match.
- With the level left empty, a **level for the button** (0.2.3) is what
  the HA button and the deck press with (`press_params`, kept in HA, so no
  new approval); the slider sets any other level. `doofer.run` without
  values takes the same.

## Success Criteria

1. An action added through the subentry flow is published to its PC,
   gets a button (and a sensor or image for info), and needs approval.
2. Reconfiguring it republishes the new definition under the same key;
   deleting it clears the definition and removes its entities.
3. Keys made from names are unique per PC across YAML and the UI; two
   actions called the same get `name` and `name_2`.
4. With no PC seen yet, Add action says to link a PC first.
5. Every existing test passes unchanged in meaning: YAML still works alone.
6. hassfest and the HACS action pass.

## Boundaries

- Unchanged: the protocol, the agent, the deck, the service `doofer.run`.
- The form does not offer parameters other than the volume level, or
  `press_params`; those stay in YAML.
- Entities are not tied to the subentry in HA's registries (they belong to
  the PC's device, which every action of that PC shares); the hub removes
  them itself, as it does for YAML.

## 0.3.0: the deck moved out

The deck went to its own project, [Doofer Deck](https://github.com/ivankaizer/doofer-deck),
which lays keys out in its own panel. The form no longer asks for a key's
colour, icon or page; a look saved before is kept on Reconfigure (and
`look:` in YAML is still accepted), so nothing that used it breaks. `deck/`
and its CI job left this repository.
