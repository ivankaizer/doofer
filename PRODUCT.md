# Doofer: product context

**What it is.** Your own PCs, run from Home Assistant: a button, an
automation or a deck key makes the PC do a predefined action (sleep, volume,
a key press, open something, a script, read a sensor, take a screenshot) and
shows what the PC answered.

**Who uses it.** Someone who already runs Home Assistant at home and wants
their PCs in it: from the couch on the HA app, from automations ("left home:
PC to sleep"), from a Stream Deck on the desk.

**What sets it apart.** The PC is the one that decides. Every version of
every action is approved on the PC itself, with its full description and a
fingerprint, so Home Assistant, the broker or anyone who gets into them can
press only what was approved. Nothing listens on the PC.

**What matters.**
- Approving is clear and rare: one dialog per new or changed action.
- Status you can trust: online within seconds of the truth, a press says
  done or why not.
- Power actions look different and ask first (in the dashboard card).
- Setting up is a broker user, one command on the PC, and YAML in HA.
