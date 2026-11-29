# Spec: server-removal — V1

Status: implemented 29 Nov 2026 (decided by the agent under the owner's standing instruction to decide)

Module `server-removal` of [the capability map](capability-map.md). Depends on
[`ha-integration`](SPEC-ha-integration.md) and [`deck-ha`](SPEC-deck-ha.md):
everything the server did for the owner now has another way.

## Objective

Only the agent and Home Assistant remain. The Click server, its database,
the phone app, the API and its tokens, pairing and the staging deploy are
removed from the repository; the agent speaks only to the broker.

## What goes

| Part | Was | Now |
|---|---|---|
| `cmd/server`, `internal/server`, `internal/store`, `internal/testdb` | the server, web UI, API, Postgres | HA and the integration |
| `internal/e2e` | server + agent end to end | the link and action tests against an in-process broker |
| `cmd/uidemo`, `dev/` | UI demo, icon generators for the web app and `internal/look` | — |
| `internal/look` | button looks and icons for the API | `look:` in HA's YAML; icons bundled with the deck |
| `internal/action/scenario.go` | scenario steps | HA scripts |
| `Dockerfile`, `docker-compose*.yml`, `.preview/` | the server image, staging on Dokploy | — |
| `DESIGN.md`, `PRODUCT.md` | the phone app's design and product notes | `PRODUCT.md` rewritten for doofer |
| Agent: `agent.go`, `sse.go`, `pair.go`, `runs.go`, `scenario.go`, `config.go`, its `backoff.go` | the server stream, heartbeats, pairing, server runs and scenarios | the broker link (`link`, `agent-actions`) |
| Agent CLI: `pair`, `unpair`, approving server actions | | `link`, `unlink`, `approve` over the broker |
| Tray: Open Click | the dashboard | — |
| CI: Postgres test job, staging deploy, server URL in builds | | Go tests without a database |

## What stays, moved

- `checkValues` and the approvals file format move into `brokeractions.go`.
- The executor tests that ran through the server path (arguments kept
  whole, timeout kills the tree, exit code and output, refused links) run
  through the broker path instead.
- Updates: the agent checks GitHub Releases of the repository
  (`agent-latest`), set at build time; the old download host was the server.

## Success Criteria

1. `go build ./...`, `go vet` (Windows, Linux), staticcheck and every test pass.
2. Nothing in the repository refers to the server's packages.
3. `click-agent` without a broker link says how to link it; with one, it
   works as before.
4. The ported executor tests pass on Windows and Linux (the Orange Pi).

## Out of Scope (Deferred)

- Turning off the old server and dropping its database:
  outside the repository; the owner does it there.
