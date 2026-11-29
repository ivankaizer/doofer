# Spec: mqtt-link — V1

Status: implemented (approved 29 Nov 2026; open questions decided: paho.mqtt.golang, mochi in tests, plain mqtt:// inside the home network)

Module `mqtt-link` of [the capability map](capability-map.md). First module;
depends on nothing.

## Objective

The agent connects to an MQTT broker and keeps that connection by itself,
so that anything on the broker can see that a PC exists and whether it is
online right now. This module adds only presence; actions come with
`agent-actions`.

The user is the PC's owner, who runs Home Assistant with the Mosquitto
add-on on the home network. After this module:

1. They make a broker user for the PC (in the Mosquitto add-on), then run
   one command on the PC with the broker's address, that user and its
   password.
2. The agent connects at once and again after every sign-in, and comes
   back by itself after the broker, the network or the PC drops out.
3. Any subscriber sees the PC (its id, name, platform, agent version) and
   whether it is online, and sees it go offline within 10 s when the PC
   freezes, loses its network or loses power.

The link knows nothing about Home Assistant: no MQTT Discovery, no entity
or device concepts. The topics are doofer's own protocol.

It runs **alongside** today's server stream: a PC can be paired with the
server, linked to a broker, or both, and each works without the other.
The server path is removed later (`server-removal`).

## The protocol (this module's contract)

All topics are under `doofer/<id>/`. `<id>` is the computer id, made once
when the PC is linked: 16 lowercase hex characters (64 random bits), kept
across renames and reconnects, new after `unlink` and a new `link`.

| Topic | Retained | QoS | Payload | Who writes |
|---|---|---|---|---|
| `doofer/<id>/status` | yes | 1 | `online` or `offline` | the agent; the broker writes `offline` as the agent's last will |
| `doofer/<id>/info` | yes | 1 | JSON, below | the agent, on every connect |

```json
{"protocol": 1, "id": "3f9c0a7d1e2b4c58", "name": "Gaming PC", "hostname": "GAMING-PC",
 "platform": "windows", "arch": "amd64", "version": "1.4.0", "features": ["actions"]}
```

- `features` lists the protocols this agent speaks on top of the link
  (`actions` from `agent-actions` on), so a subscriber can tell what an
  agent can do without guessing from its version.

- `protocol` is the version of this protocol. A subscriber that doesn't
  know the number must not guess: it says the agent is too new or too old.
- `name` is what the PC was called when it was linked (by default its
  computer name). Renaming it is a subscriber's business (HA's device
  name); the agent doesn't take names from the broker.
- On every connect the agent publishes `info`, then `status` = `online`, in
  that order, so a subscriber never sees an online PC it knows nothing about.
- A clean exit (Quit, `stop`, sign-out, shutdown) publishes `offline`
  before disconnecting. An unclean end leaves it to the last will.
- `unlink` publishes empty retained payloads on both topics. That deletes
  them from the broker, so the PC disappears for subscribers rather than
  staying offline forever.

Connection settings:

- MQTT 3.1.1. Client id `doofer-<id>`. Clean session: the broker keeps
  nothing for the agent while it is away, so nothing can arrive late (the
  "no queue" rule carries over).
- Keep-alive 5 s. The broker drops a silent client after 1.5 × keep-alive
  and then publishes the last will, so offline shows within about 8 s.
- Last will: `doofer/<id>/status`, `offline`, retained, QoS 1.
- Reconnect with the existing `backoff`: 1 s doubling to 30 s with jitter,
  reset after a connection that lasted over a minute.

## Commands (user-facing)

The binary is still `click-agent` until `public-release`; only the new
commands are listed.

```powershell
# Windows PowerShell (5.1): the password is read from stdin, never from the command line
$p = Read-Host "Broker password" -AsSecureString
[Net.NetworkCredential]::new("", $p).Password | .\click-agent.exe link --broker mqtt://homeassistant.local:1883 --user gaming-pc

.\click-agent.exe link --broker mqtts://ha.example.com:8883 --user gaming-pc --ca .\broker-ca.pem   # TLS with its own CA
.\click-agent.exe link --name "Gaming PC" --broker mqtt://192.168.1.10:1883 --user gaming-pc      # another name
.\click-agent.exe unlink                                                                           # forget the broker, delete this PC's topics
```

- `link` checks the address, connects once with the given credentials,
  and fails with a clear message when that doesn't work (wrong password,
  broker unreachable, certificate not trusted). Nothing is saved then. On
  success it saves the settings and starts the agent (or makes the running
  one pick them up), and prints the computer id.
- `link` on a PC that is already linked replaces the broker settings and
  keeps the id.
- **Broker address**: `mqtts://host[:port]` (default 8883) anywhere.
  `mqtt://host[:port]` (default 1883) only when the host is a loopback or
  private address (RFC 1918, RFC 4193, link-local), as an IP literal or a
  name that resolves only to such addresses, checked again on every
  connect. A plain-text password is fine inside the home network, never
  across the internet.
- `--ca FILE`: PEM certificates the broker's certificate must chain to,
  instead of the system's roots (Mosquitto with a self-signed CA). Kept
  with the settings.
- The password is stored protected with `Platform.Protect` (DPAPI on
  Windows), like the device credential today, and never logged, printed or
  put in a diagnostics report.

The tray and diagnostics:

- Tray icon: blue when every configured link is connected (server stream
  and/or broker), grey otherwise.
- Diagnostics report: a **Broker** section with the address, the user, the
  computer id, connected or not, since when, the last error.

## Tech Stack

- Go 1.27, as the rest of the agent. Windows for now; Linux in `linux-agent`.
- MQTT client: **`github.com/eclipse/paho.mqtt.golang` v1.5** (needs
  approval: new dependency, see Open Questions). MQTT 3.1.1, TLS, last
  will, keep-alive, and auto-reconnect turned off so our own backoff and
  state reporting stay in charge.
- Test broker: **`github.com/mochi-mqtt/server/v2`**, used only in
  `_test.go` files (needs approval too). Never part of the agent binary.

## Commands (development)

```sh
go test -race ./internal/agent/...                         # agent, including the link against the in-process broker
GOOS=windows go vet ./... && GOOS=linux go vet ./...
staticcheck ./...
gofmt -l .                                                  # must print nothing
GOOS=windows go build -trimpath -ldflags "-H=windowsgui -s -w" -o click-agent.exe ./cmd/agent
```

By hand against a real broker:

```sh
mosquitto_sub -h homeassistant.local -u ha-user -P … -v -t 'doofer/#'   # watch info and status
```

## Project Structure

```
internal/agent/link/        → new package: the MQTT link (connect, last will, info/status, reconnect)
internal/agent/link/*_test.go → its tests, against an in-process broker
internal/agent/link/linktest/ → the in-process broker, a watcher and a freezable proxy, for tests only
internal/agent/linkconfig.go → the broker settings on disk (link.json beside agent.json)
internal/agent/cli.go       → link / unlink commands; run starts the link when configured
internal/agent/diagnostics.go → the Broker section
internal/agent/tray_windows.go → icon state from all configured links
README.md                   → a section on linking to a broker
```

The link is its own package so `agent-actions` builds on it without
touching the server code that `server-removal` will delete.

## Code Style

As the agent is written today: small functions, a comment that says why,
errors wrapped with what was being done, no panics, settings validated in
one place.

```go
// brokerAddr checks a broker address. mqtts is allowed anywhere; plain mqtt
// only inside the home network, because the password travels in clear.
func brokerAddr(raw string, resolve func(string) ([]net.IP, error)) (u *url.URL, err error) {
	u, err = url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" {
		return nil, fmt.Errorf("broker address %q must look like mqtt://homeassistant.local:1883", raw)
	}
	switch u.Scheme {
	case "mqtts":
		return u, nil
	case "mqtt":
		if err := mustBePrivate(u.Hostname(), resolve); err != nil {
			return nil, fmt.Errorf("broker address %q: %w; use mqtts:// outside the home network", raw, err)
		}
		return u, nil
	}
	return nil, fmt.Errorf("broker address %q must start with mqtt:// or mqtts://", raw)
}
```

Names: topics and payload keys in `snake_case`, Go as usual. Log lines are
`slog` key/value pairs ("connected", "broker", addr). Never the password.

## Testing Strategy

- **Unit**: broker address rules (each scheme, IP literal, names resolving
  to private, public or mixed addresses, user info and paths refused);
  settings round-trip with the password protected; `info` payload shape;
  backoff reset.
- **Against an in-process broker** (mochi, on a loopback port, in tests
  only): connect publishes `info` then `online`; the last will is
  `offline` when the client is cut off without a disconnect; a clean stop
  publishes `offline`; reconnect after the broker restarts; wrong password
  fails `link` with a clear message and saves nothing; `unlink` empties both
  retained topics; TLS with `--ca` accepts the broker's self-signed
  certificate and refuses another one.
- **Presence timing**: with the client frozen (connection open, no
  traffic), a subscriber sees `offline` within 10 s.
- **Rules that hold for the whole agent**: the password never appears in
  the log, the diagnostics report or an error message
  (`TestAgentNeverLogsCredential` extended). The no-listener test
  (`TestAgentOpensNoListeners`) covers **every** agent package, including
  `internal/agent/link`; today it reads only `internal/agent/*.go`.
- **By hand**, once: link the real gaming PC to HA's Mosquitto, watch
  `doofer/#` with `mosquitto_sub`, then sleep the PC, pull its cable and
  quit the agent, and check what a subscriber sees each time.
- Existing tests stay green: the server path is untouched.

## Boundaries

- **Always**: the agent makes only outbound connections; clean sessions,
  never a queue; the password is protected at rest and never shown or
  logged; `gofmt`, vet, staticcheck and the race-detector tests pass
  before a commit.
- **Ask first**: any dependency beyond the two named here; changing a topic
  name or the `info` payload once this spec is approved (subscribers will
  rely on them); anything that touches the server code or the server
  stream.
- **Never**: a listening socket in the agent; MQTT Discovery or any
  HA-specific topic or field; a password or credential on the command line,
  in a log or in a retained message; persistent sessions or retained
  messages other than `info` and `status`.

## Success Criteria

1. `link` with a correct broker, user and password connects, saves the
   settings and prints the computer id. With a wrong password, an
   unreachable broker or an untrusted certificate it says which, and saves
   nothing.
2. `mqtt://` to a public address is refused, as an IP literal or a name.
   `mqtts://` works anywhere. `--ca` makes a self-signed broker trusted.
3. A subscriber to `doofer/#` sees `info` and then `online` within 5 s of
   the agent starting, with the payload shape above.
4. Quitting the agent shows `offline` at once. A frozen agent or a pulled
   network cable shows `offline` within 10 s.
5. After the broker restarts, or the network comes back, the agent is back
   `online` without anyone doing anything, within the backoff's 30 s cap.
6. `unlink` leaves no retained `doofer/<id>/…` topic behind, and the agent
   no longer connects.
7. The password is in no log line, error, diagnostics report or process
   command line, and is stored only protected.
8. The no-listener test covers `internal/agent/link`, and every existing
   test still passes. A PC that is only paired with the server works as
   before.

## Out of Scope (Deferred)

- Actions, approvals, runs: `agent-actions`.
- Anything in Home Assistant: `ha-integration`.
- The Linux agent and a Linux way to protect the password: `linux-agent`.
- MQTT 5: nothing here needs it, and 3.1.1 works with every broker.
- Client certificates for the broker: user and password is what the Mosquitto add-on offers by default.
- MQTT over WebSockets: for brokers only reachable through a web proxy; not the home case.
- A topic prefix other than `doofer/`: one HA per broker is the expected setup.
- Setting up the broker user from HA (a code shown in HA instead of a password): belongs with `ha-integration`, if ever.
- Broker ACLs that keep one PC's user to its own topics: worth documenting in `ha-integration`; nothing for the agent to do.

## Open Questions

1. **The MQTT library.** `paho.mqtt.golang` (Eclipse, dual EPL-2.0 / EDL-1.0,
   which is BSD-style; pulls in `gorilla/websocket` and `golang.org/x/net`)
   or our own minimal MQTT 3.1.1 client (connect, publish, subscribe,
   ping; about 500 lines, no dependency, but our own code to get right). I
   recommend paho: it is widely used and its maintainers are the Eclipse
   MQTT project.
2. **The test broker.** `mochi-mqtt/server` in tests, or Mosquitto in CI as
   a service container (closer to the real thing, but tests then skip
   locally without it, like the database tests). I recommend mochi for the
   suite, plus the by-hand check against the real Mosquitto.
3. **Plain `mqtt://` inside the home network.** Allowed here because the
   Mosquitto add-on listens on plain 1883 by default. The other choice is
   TLS only, which means setting up certificates in the add-on first.
