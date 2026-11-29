# Spec: deck-ha — V1

Status: implemented 29 Nov 2026 (decided by the agent under the owner's standing instruction to decide)

Module `deck-ha` of [the capability map](capability-map.md). Depends on
[`ha-integration`](SPEC-ha-integration.md).

## Objective

The Click deck (a Stream Deck Neo on an Orange Pi, `deck/`) takes its keys
from Home Assistant instead of Click's server, so it keeps working once the
server is gone. Everything else stays: power keys ask twice, an offline PC
is woken with Wake-on-LAN, extra keys call HA services, the deck sleeps.

## How

- **Connection**: `home_assistant: {url, token_file}` in the deck's config
  (a long-lived access token). `server` and `token_file` are gone.
- **Keys**: `GET /api/states`; the Doofer integration's buttons carry
  `doofer_computer`, `computer_name`, `action_name`, `key`, `kind`,
  `power`, `state` (approved / pending / invalid), `params`,
  `needs_values` and `look` (`color`, `icon`, `page`, `position`). The
  integration's YAML gains an optional `look:` per action for that; it is
  appearance only and never sent to the PC.
- **Online**: the integration's Online sensors, by `doofer_computer`.
- **Pages**: the `look.page` names, in YAML order.
- **Icons**: bundled with the deck (`deck/icons.json`, exported from
  `internal/look`, Lucide under ISC in `deck/LICENSE-lucide`), as the
  server used to serve them.
- **Press**: `POST /api/services/doofer/run?return_response` with
  `computer`, `action`, `params`, `wait` 25 s; the response is the run.
  A timeout shows as failed.
- **Values**: `params:` in the deck's config by action key (or
  `<computer id>/<key>`), or `press_params` in HA's YAML.
- **Scenarios**: gone from the deck (HA scripts do that).

## Testing

`python3 -m unittest -v` in `deck/`: the controller with a fake API as
before, plus the HA API against a fake `requests` session (states parsed
into computers, actions and pages; a press is `doofer.run` with the right
body; a timeout fails; a pending key is not sent). The integration's tests
check the attributes.

## Out of Scope (Deferred)

- Switching the deck on the board itself: it keeps the Click build until
  the integration runs in the owner's HA.
- HA's WebSocket API for live updates (the deck polls every 5 s, as before).
