# Spec: public-release — V1

Status: implemented in the repository 29 Nov 2026; the GitHub switches are the owner's (decided by the agent under the owner's standing instruction to decide)

Module `public-release` of [the capability map](capability-map.md).

## Objective

The repository is ready to be public and to be added to HACS: the project
is called doofer everywhere, it has a licence and a README for people who
have never seen it, CI builds and releases the agents, and the integration
passes HACS's and hassfest's checks.

## Done in the repository

- **Rename.** Go module `github.com/ivankaizer/doofer`; the binary
  `doofer-agent` (Windows `doofer-agent.exe`, `-arm64.exe`; Linux
  `doofer-agent-linux-amd64`, `-arm64`, `-armv7`); data in
  `%LOCALAPPDATA%\Doofer` and `~/.local/state/doofer`; the Apps entry, Start
  menu shortcut, Run key and instance mutex as Doofer; the tray and every
  message say Doofer. The deck is `doofer_deck.py` with the `doofer-deck`
  service and folders. The integration's domain was `doofer` from the start.
- **Dead code.** The server's `action.Hash` goes; its tests now cover
  `KeyedHash`, the hash that is approved.
- **Docs.** `README.md` (what it is, setting up the broker user, the agent,
  the integration, YAML, approving; the actions; the rules the code
  enforces), `PRODUCT.md`, `deck/README.md` (and, kept private, the board's runbook with how to
  move the board from the Click build).
- **Licence.** MIT (`LICENSE`); Lucide's ISC licence for the deck's icons.
- **HACS.** `hacs.json` at the root, the integration in
  `custom_components/doofer` with a complete manifest; CI runs hassfest and
  the HACS action (brands ignored until a brand PR).
- **Releases.** CI on `main` publishes all agents with `SHA256SUMS` to the
  rolling `agent-latest` pre-release of this repository, which is also
  where the agents look for updates; a `v*` tag makes a release of its own.

## Left to the owner (outside the repository, or not reversible)

1. Rename the GitHub repository to `doofer` (`gh repo rename doofer`); the
   module path and the manifest's links already say
   `github.com/ivankaizer/doofer`.
2. Make it public (`gh repo edit --visibility public
   --accept-visibility-change-consequences`). The whole history becomes
   public, including the server code it removed.
3. Fix GitHub Actions billing (jobs have not started since 27 Nov), merge,
   and tag `v0.1.0`.
4. Give the repository a description and the topics HACS expects
   (`home-assistant`, `hacs`, `integration`), then add it as a custom
   repository in HACS, or submit it to the HACS default list.
5. Retire the old Click server.

## Out of Scope (Deferred)

- A brand (icon and logo) PR to home-assistant/brands.
- Code signing for the Windows agent.
