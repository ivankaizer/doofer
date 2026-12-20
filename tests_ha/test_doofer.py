"""Tests of the Doofer integration against HA's MQTT mock.

The PC side is played by firing the messages its agent would publish
(spec/SPEC-mqtt-link.md, spec/SPEC-agent-actions.md).
"""

from __future__ import annotations

import asyncio
import json
import time

import pytest
from pytest_homeassistant_custom_component.common import async_fire_mqtt_message

from homeassistant.core import HomeAssistant
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers import entity_registry as er, issue_registry as ir
from homeassistant.setup import async_setup_component

from custom_components.doofer.const import DOMAIN

PC = "3f9c0a7d1e2b4c58"
HASH = "a" * 64

ACTIONS = {
    "sleep": {"name": "Sleep", "kind": "power", "mode": "sleep", "look": {"icon": "moon", "page": "Night"}},
    "volume": {
        "name": "Volume",
        "kind": "volume",
        "mode": "set",
        "level": "{level}",
        "params": [{"name": "level", "type": "int", "min": 0, "max": 100}],
    },
    "volume_30": {
        "name": "Volume 30",
        "kind": "volume",
        "mode": "set",
        "level": "{level}",
        "params": [{"name": "level", "type": "int", "min": 0, "max": 100}],
        "press_params": {"level": 30},
    },
    "cpu": {"name": "CPU temperature", "kind": "info", "mode": "cpu_temp"},
    "screen": {"name": "Screenshot", "kind": "info", "mode": "screenshot"},
}


def topic(suffix: str) -> str:
    return f"doofer/{PC}/{suffix}"


def fire(hass, suffix, payload, retain=False):
    """A message as the broker delivers it live (retained ones only on subscribe)."""
    async_fire_mqtt_message(hass, topic(suffix), payload if isinstance(payload, (str, bytes)) else json.dumps(payload), retain=retain)


async def setup(hass: HomeAssistant, mqtt_mock, actions=None):
    assert await async_setup_component(
        hass, DOMAIN, {DOMAIN: {"computers": [{"id": PC, "actions": ACTIONS if actions is None else actions}]}}
    )
    await hass.async_block_till_done()
    await hass.async_block_till_done()


def pc_online(hass):
    fire(hass, "info", {"protocol": 1, "id": PC, "name": "Gaming PC", "hostname": "GAMING-PC", "platform": "windows",
                        "arch": "amd64", "version": "1.4.0", "features": ["actions"]})
    fire(hass, "status", "online")


def state(hass, key, st, h=HASH, error=None):
    fire(hass, f"actions/{key}/state", {"state": st, "hash": h, "fingerprint": "aaaa-aaaa-aaaa", **({"error": error} if error else {})})


def published(mqtt_mock, suffix):
    """Payloads published on a topic, in order."""
    return [c.args[1] for c in mqtt_mock.async_publish.call_args_list if c.args[0] == topic(suffix)]


def entity(hass, platform, unique):
    return er.async_get(hass).async_get_entity_id(platform, DOMAIN, unique)


async def test_publishes_yaml_definitions(hass: HomeAssistant, mqtt_mock) -> None:
    await setup(hass, mqtt_mock)
    sleep = published(mqtt_mock, "actions/sleep/definition")
    assert sleep and json.loads(sleep[-1]) == {"name": "Sleep", "kind": "power", "mode": "sleep", "timeout_seconds": 10}
    calls = [c for c in mqtt_mock.async_publish.call_args_list if c.args[0] == topic("actions/sleep/definition")]
    assert calls[-1].args[2] == 1 and calls[-1].args[3] is True  # QoS 1, retained
    vol = json.loads(published(mqtt_mock, "actions/volume_30/definition")[-1])
    assert "press_params" not in vol and vol["timeout_seconds"] == 30
    assert json.loads(published(mqtt_mock, "actions/screen/definition")[-1])["timeout_seconds"] == 20


async def test_clears_keys_no_longer_in_yaml(hass: HomeAssistant, mqtt_mock) -> None:
    await setup(hass, mqtt_mock, {"sleep": ACTIONS["sleep"]})
    fire(hass, "actions/old/definition", '{"name":"Old","kind":"keys","keys":"f1","timeout_seconds":5}')
    await hass.async_block_till_done()
    assert "" in published(mqtt_mock, "actions/old/definition")


async def test_online_sensor_and_device(hass: HomeAssistant, mqtt_mock) -> None:
    await setup(hass, mqtt_mock)
    pc_online(hass)
    await hass.async_block_till_done()
    eid = entity(hass, "binary_sensor", f"{PC}_online")
    assert eid and hass.states.get(eid).state == "on"
    fire(hass, "status", "offline")
    await hass.async_block_till_done()
    assert hass.states.get(eid).state == "off"


async def test_button_follows_approval(hass: HomeAssistant, mqtt_mock) -> None:
    await setup(hass, mqtt_mock)
    pc_online(hass)
    await hass.async_block_till_done()
    eid = entity(hass, "button", f"{PC}_sleep_button")
    assert hass.states.get(eid).state == "unavailable"  # the PC has not answered
    state(hass, "sleep", "pending")
    await hass.async_block_till_done()
    st = hass.states.get(eid)
    assert st.state != "unavailable" and st.attributes["state"] == "pending"
    assert st.attributes["approval"] == "waiting for approval on the PC"
    assert st.attributes["fingerprint"] == "aaaa-aaaa-aaaa"
    with pytest.raises(HomeAssistantError, match="waiting for approval"):
        await hass.services.async_call("button", "press", {"entity_id": eid}, blocking=True)
    assert not published(mqtt_mock, "run")  # nothing was sent to the PC
    state(hass, "sleep", "approved")
    await hass.async_block_till_done()
    assert hass.states.get(eid).attributes["state"] == "approved"
    # A button whose action needs values and has no press_params says so.
    state(hass, "volume", "approved")
    await hass.async_block_till_done()
    with pytest.raises(HomeAssistantError, match="needs a value"):
        await hass.services.async_call("button", "press", {"entity_id": entity(hass, "button", f"{PC}_volume_button")}, blocking=True)
    # Offline: unavailable.
    fire(hass, "status", "offline")
    await hass.async_block_till_done()
    assert hass.states.get(eid).state == "unavailable"


async def test_repairs_issue_for_pending_and_invalid(hass: HomeAssistant, mqtt_mock) -> None:
    await setup(hass, mqtt_mock)
    pc_online(hass)
    state(hass, "sleep", "pending")
    state(hass, "cpu", "invalid", error="mode must be one of cpu_temp, system")
    await hass.async_block_till_done()
    issues = ir.async_get(hass)
    pending = issues.async_get_issue(DOMAIN, f"pending_{PC}")
    assert pending and "Sleep" in pending.translation_placeholders["actions"]
    invalid = issues.async_get_issue(DOMAIN, f"invalid_{PC}")
    assert invalid and "mode must be" in invalid.translation_placeholders["actions"]
    state(hass, "sleep", "approved")
    state(hass, "cpu", "approved")
    await hass.async_block_till_done()
    assert issues.async_get_issue(DOMAIN, f"pending_{PC}") is None
    assert issues.async_get_issue(DOMAIN, f"invalid_{PC}") is None


async def answer_presses(hass, mqtt_mock, result):
    """Act as the agent: answer the next press with result."""
    for _ in range(100):
        presses = published(mqtt_mock, "run")
        if presses:
            press = json.loads(presses[-1])
            fire(hass, f"runs/{press['run_id']}", {"run_id": press["run_id"], "key": press["key"], **result})
            return press
        await asyncio.sleep(0.01)
    raise AssertionError("no press published")


async def test_button_press(hass: HomeAssistant, mqtt_mock) -> None:
    await setup(hass, mqtt_mock)
    pc_online(hass)
    state(hass, "volume_30", "approved")
    await hass.async_block_till_done()
    eid = entity(hass, "button", f"{PC}_volume_30_button")
    task = hass.async_create_task(hass.services.async_call("button", "press", {"entity_id": eid}, blocking=True))
    press = await answer_presses(hass, mqtt_mock, {"status": "ok", "output": "Volume 30"})
    await task
    assert press["key"] == "volume_30" and press["hash"] == HASH and press["params"] == {"level": 30}
    assert abs(press["sent_at"] / 1000 - time.time()) < 5 and len(press["run_id"]) == 20


async def test_button_press_failure_raises(hass: HomeAssistant, mqtt_mock) -> None:
    await setup(hass, mqtt_mock)
    pc_online(hass)
    state(hass, "sleep", "approved")
    await hass.async_block_till_done()
    eid = entity(hass, "button", f"{PC}_sleep_button")
    task = hass.async_create_task(hass.services.async_call("button", "press", {"entity_id": eid}, blocking=True))
    await answer_presses(hass, mqtt_mock, {"status": "failed", "error": "Refused by the PC: this version of the action was not approved here"})
    with pytest.raises(HomeAssistantError, match="not approved here"):
        await task


async def test_run_service_returns_the_run(hass: HomeAssistant, mqtt_mock) -> None:
    await setup(hass, mqtt_mock)
    pc_online(hass)
    state(hass, "volume", "approved")
    await hass.async_block_till_done()
    task = hass.async_create_task(
        hass.services.async_call(DOMAIN, "run", {"computer": PC, "action": "volume", "params": {"level": 42}}, blocking=True, return_response=True)
    )
    press = await answer_presses(hass, mqtt_mock, {"status": "ok", "output": "Volume 42", "exit_code": 0})
    resp = await task
    assert press["params"] == {"level": 42}
    assert resp["status"] == "ok" and resp["output"] == "Volume 42" and resp["exit_code"] == 0


async def test_run_service_timeout_and_refusals(hass: HomeAssistant, mqtt_mock) -> None:
    await setup(hass, mqtt_mock)
    pc_online(hass)
    state(hass, "sleep", "approved")
    state(hass, "cpu", "pending")
    await hass.async_block_till_done()
    resp = await hass.services.async_call(DOMAIN, "run", {"computer": PC, "action": "sleep", "wait": 0.5}, blocking=True, return_response=True)
    assert resp["status"] == "timeout"
    resp = await hass.services.async_call(DOMAIN, "run", {"computer": PC, "action": "cpu"}, blocking=True, return_response=True)
    assert resp["status"] == "failed" and "waiting for approval" in resp["error"]
    resp = await hass.services.async_call(DOMAIN, "run", {"computer": PC, "action": "nope"}, blocking=True, return_response=True)
    assert resp["status"] == "failed" and "no action" in resp["error"]
    fire(hass, "status", "offline")
    await hass.async_block_till_done()
    resp = await hass.services.async_call(DOMAIN, "run", {"computer": PC, "action": "sleep"}, blocking=True, return_response=True)
    assert resp["status"] == "failed" and "offline" in resp["error"]


async def test_info_sensor_and_screenshot(hass: HomeAssistant, mqtt_mock) -> None:
    await setup(hass, mqtt_mock)
    pc_online(hass)
    fire(hass, "actions/cpu/last", {"run_id": "r1", "key": "cpu", "status": "ok", "output": "52 °C\nmore", "finished_at": 1764412800900})
    await hass.async_block_till_done()
    sid = entity(hass, "sensor", f"{PC}_cpu_sensor")
    st = hass.states.get(sid)
    assert st.state == "52 °C" and st.attributes["output"] == "52 °C\nmore"

    iid = entity(hass, "image", f"{PC}_screen_image")
    assert iid
    async_fire_mqtt_message(hass, topic("runs/r2/image"), b"\xff\xd8jpeg\xff\xd9")
    fire(hass, "runs/r2", {"run_id": "r2", "key": "screen", "status": "ok", "image": True})
    await hass.async_block_till_done()
    hub = hass.data[DOMAIN]["hub"]
    assert hub.computers[PC].actions["screen"].image == b"\xff\xd8jpeg\xff\xd9"
    assert hass.states.get(iid).state not in ("unknown", "unavailable")


async def test_yaml_schema_rejects_bad_keys_and_ids(hass: HomeAssistant, mqtt_mock) -> None:
    assert not await async_setup_component(hass, DOMAIN, {DOMAIN: {"computers": [{"id": "nothex", "actions": {}}]}})


async def test_yaml_schema_rejects_bad_action_key(hass: HomeAssistant, mqtt_mock) -> None:
    assert not await async_setup_component(
        hass, DOMAIN, {DOMAIN: {"computers": [{"id": PC, "actions": {"Bad-Key": ACTIONS["sleep"]}}]}}
    )


async def test_removed_action_entities_go_away_on_reload(hass: HomeAssistant, mqtt_mock) -> None:
    await setup(hass, mqtt_mock)
    assert entity(hass, "button", f"{PC}_cpu_button")
    hub = hass.data[DOMAIN]["hub"]
    await hub.async_apply({PC: {"sleep": ACTIONS["sleep"]}})
    await hass.async_block_till_done()
    assert entity(hass, "button", f"{PC}_cpu_button") is None
    assert entity(hass, "sensor", f"{PC}_cpu_sensor") is None
    assert entity(hass, "button", f"{PC}_sleep_button")


async def test_attributes_for_a_deck(hass: HomeAssistant, mqtt_mock) -> None:
    await setup(hass, mqtt_mock)
    pc_online(hass)
    state(hass, "sleep", "approved")
    state(hass, "volume", "approved")
    await hass.async_block_till_done()
    a = hass.states.get(entity(hass, "button", f"{PC}_sleep_button")).attributes
    assert a["doofer_computer"] == PC and a["computer_name"] == "Gaming PC" and a["kind"] == "power" and a["power"] is True
    assert a["action_name"] == "Sleep" and a["key"] == "sleep"
    assert a["look"] == {"icon": "moon", "page": "Night", "position": 0}
    assert "look" not in json.loads(published(mqtt_mock, "actions/sleep/definition")[-1])  # appearance never goes to the PC
    v = hass.states.get(entity(hass, "button", f"{PC}_volume_button")).attributes
    assert v["needs_values"] is True and v["params"][0]["name"] == "level" and v["look"]["position"] == 1
    o = hass.states.get(entity(hass, "binary_sensor", f"{PC}_online")).attributes
    assert o["doofer_computer"] == PC and o["computer_name"] == "Gaming PC"


SWITCHER = {**ACTIONS, "windows": {"name": "Windows", "kind": "windows"}}
PNG = b"\x89PNG\r\n\x1a\nicon"


def icon_id(png: bytes) -> str:
    import hashlib

    return hashlib.sha256(png).hexdigest()[:16]


async def test_window_switcher_sensor(hass: HomeAssistant, mqtt_mock, hass_client) -> None:
    await setup(hass, mqtt_mock, SWITCHER)
    assert json.loads(published(mqtt_mock, "actions/windows/definition")[-1]) == {
        "name": "Windows", "kind": "windows", "timeout_seconds": 30}
    pc_online(hass)
    state(hass, "windows", "approved")
    await hass.async_block_till_done()
    sid = entity(hass, "sensor", f"{PC}_windows_sensor")
    st = hass.states.get(sid)
    assert st.state == "unknown" and st.attributes["windows"] == []  # nothing listed yet

    icon = icon_id(PNG)
    async_fire_mqtt_message(hass, topic(f"icons/{icon}"), PNG, retain=True)
    async_fire_mqtt_message(hass, topic("icons/0123456789abcdef"), b"not the icon it says it is", retain=True)
    fire(hass, "windows", {"windows": [
        {"id": "1001", "title": "notes.txt - Editor", "app": "notepad", "icon": icon},
        {"id": "2002", "title": "News", "app": "brave", "icon": "0123456789abcdef"},
        {"id": "0x5", "title": "not a window id"},
    ]})
    await hass.async_block_till_done()
    st = hass.states.get(sid)
    assert st.state == "2"
    a = st.attributes
    assert a["doofer_windows"] is True and a["doofer_computer"] == PC and a["key"] == "windows" and a["state"] == "approved"
    assert a["windows"] == [
        {"id": "1001", "title": "notes.txt - Editor", "app": "notepad", "icon": f"/api/doofer/icons/{PC}/{icon}"},
        {"id": "2002", "title": "News", "app": "brave", "icon": None},
    ]

    client = await hass_client()
    r = await client.get(f"/api/doofer/icons/{PC}/{icon}")
    assert r.status == 200 and r.content_type == "image/png" and await r.read() == PNG
    assert (await client.get(f"/api/doofer/icons/{PC}/0123456789abcdef")).status == 404
    assert (await client.get(f"/api/doofer/icons/{PC}/nothex")).status == 404

    # The button can't be pressed alone: it says how.
    b = hass.states.get(entity(hass, "button", f"{PC}_windows_button")).attributes
    assert b["needs_values"] is True and b["kind"] == "windows"
    with pytest.raises(HomeAssistantError, match="doofer.run"):
        await hass.services.async_call("button", "press", {"entity_id": entity(hass, "button", f"{PC}_windows_button")}, blocking=True)

    # Waiting for approval again (an edit): no windows, and it says why.
    state(hass, "windows", "pending")
    await hass.async_block_till_done()
    st = hass.states.get(sid)
    assert st.state == "unknown" and st.attributes["windows"] == [] and st.attributes["state"] == "pending"

    # A cleared list (the agent stopped listing): no windows.
    state(hass, "windows", "approved")
    fire(hass, "windows", "")
    await hass.async_block_till_done()
    assert hass.states.get(sid).state == "unknown"


async def test_window_icons_need_authentication(hass: HomeAssistant, mqtt_mock, hass_client_no_auth) -> None:
    await setup(hass, mqtt_mock, SWITCHER)
    async_fire_mqtt_message(hass, topic(f"icons/{icon_id(PNG)}"), PNG, retain=True)
    await hass.async_block_till_done()
    client = await hass_client_no_auth()
    assert (await client.get(f"/api/doofer/icons/{PC}/{icon_id(PNG)}")).status == 401


async def test_window_press_through_run(hass: HomeAssistant, mqtt_mock) -> None:
    await setup(hass, mqtt_mock, SWITCHER)
    pc_online(hass)
    state(hass, "windows", "approved")
    await hass.async_block_till_done()
    task = hass.async_create_task(hass.services.async_call(
        DOMAIN, "run", {"computer": PC, "action": "windows", "params": {"window": "1001"}}, blocking=True, return_response=True))
    press = await answer_presses(hass, mqtt_mock, {"status": "ok", "output": "In front: notes.txt - Editor"})
    resp = await task
    assert press["key"] == "windows" and press["params"] == {"window": "1001"}
    assert resp["status"] == "ok" and resp["output"] == "In front: notes.txt - Editor"
