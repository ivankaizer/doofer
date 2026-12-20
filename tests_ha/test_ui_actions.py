"""Actions made in the UI: the Add action subentry flow (spec/SPEC-ha-actions-ui.md)."""

from __future__ import annotations

import json

from pytest_homeassistant_custom_component.common import MockConfigEntry

from homeassistant.config_entries import SOURCE_RECONFIGURE, SOURCE_USER
from homeassistant.core import HomeAssistant
from homeassistant.data_entry_flow import FlowResultType
from homeassistant.setup import async_setup_component

from custom_components.doofer.config_flow import new_key
from custom_components.doofer.const import DOMAIN

from test_doofer import PC, entity, pc_online, published, state

OTHER = "0123456789abcdef"


async def ui_setup(hass: HomeAssistant, yaml_actions=None, subentries=None) -> MockConfigEntry:
    """Doofer with an entry (as after Add integration), and YAML if given."""
    config = {DOMAIN: {"computers": [{"id": PC, "actions": yaml_actions}]}} if yaml_actions else {}
    entry = MockConfigEntry(domain=DOMAIN, unique_id=DOMAIN, title="Doofer", data={}, subentries_data=subentries or [])
    entry.add_to_hass(hass)
    assert await async_setup_component(hass, DOMAIN, config)
    await hass.async_block_till_done()
    return entry


async def add(hass: HomeAssistant, entry, first: dict, details: dict):
    result = await hass.config_entries.subentries.async_init((entry.entry_id, "action"), context={"source": SOURCE_USER})
    assert result["type"] is FlowResultType.FORM and result["step_id"] == "user"
    result = await hass.config_entries.subentries.async_configure(result["flow_id"], {"computer": PC, **first})
    assert result["type"] is FlowResultType.FORM and result["step_id"] == first["kind"]
    result = await hass.config_entries.subentries.async_configure(result["flow_id"], details)
    await hass.async_block_till_done()
    return result


def subentry(entry, key):
    return next(s for s in entry.subentries.values() if s.data["key"] == key)


async def test_add_action_publishes_it_and_makes_a_button(hass: HomeAssistant, mqtt_mock) -> None:
    entry = await ui_setup(hass)
    pc_online(hass)
    await hass.async_block_till_done()
    result = await add(hass, entry, {"name": "Shut down", "kind": "power"}, {"mode": "shutdown"})
    assert result["type"] is FlowResultType.CREATE_ENTRY and result["title"] == "Shut down"
    sub = subentry(entry, "shut_down")
    assert sub.unique_id == f"{PC}_shut_down" and sub.data["computer"] == PC
    assert json.loads(published(mqtt_mock, "actions/shut_down/definition")[-1]) == {
        "name": "Shut down", "kind": "power", "mode": "shutdown", "timeout_seconds": 10,
    }
    eid = entity(hass, "button", f"{PC}_shut_down_button")
    assert eid
    state(hass, "shut_down", "pending")
    await hass.async_block_till_done()
    attrs = hass.states.get(eid).attributes
    assert attrs["state"] == "pending" and attrs["look"] == {"position": 0}


async def test_each_kind_builds_the_definition_the_agent_takes(hass: HomeAssistant, mqtt_mock) -> None:
    entry = await ui_setup(hass)
    pc_online(hass)
    await hass.async_block_till_done()
    await add(hass, entry, {"name": "Switch window", "kind": "keys"}, {"keys": " alt + tab "})
    await add(hass, entry, {"name": "Steam", "kind": "open"}, {"target": "steam://open/bigpicture"})
    await add(hass, entry, {"name": "Volume 30", "kind": "volume"}, {"mode": "set", "level": 30})
    await add(hass, entry, {"name": "Volume", "kind": "volume"}, {"mode": "set"})
    await add(hass, entry, {"name": "Mute", "kind": "volume"}, {"mode": "toggle_mute"})
    await add(hass, entry, {"name": "Screenshot", "kind": "info"}, {"mode": "screenshot"})
    await add(hass, entry, {"name": "Hello", "kind": "script"}, {"shell": "powershell", "script": "echo 1\r\necho 2", "timeout_seconds": 15})

    def definition(key):
        return json.loads(published(mqtt_mock, f"actions/{key}/definition")[-1])

    assert definition("switch_window")["keys"] == "alt+tab"
    assert definition("steam")["target"] == "steam://open/bigpicture"
    assert definition("volume_30")["level"] == "30" and "params" not in definition("volume_30")
    assert definition("volume")["level"] == "{level}" and definition("volume")["params"][0]["name"] == "level"
    assert "level" not in definition("mute")
    assert definition("screenshot") == {"name": "Screenshot", "kind": "info", "mode": "screenshot", "timeout_seconds": 20}
    assert definition("hello")["script"] == "echo 1\necho 2" and definition("hello")["timeout_seconds"] == 15
    assert entity(hass, "image", f"{PC}_screenshot_image")
    # A level asked on each press: the button says it needs values.
    state(hass, "volume", "approved")
    await hass.async_block_till_done()
    assert hass.states.get(entity(hass, "button", f"{PC}_volume_button")).attributes["needs_values"] is True


async def test_form_says_what_is_missing(hass: HomeAssistant, mqtt_mock) -> None:
    entry = await ui_setup(hass)
    pc_online(hass)
    await hass.async_block_till_done()
    result = await hass.config_entries.subentries.async_init((entry.entry_id, "action"), context={"source": SOURCE_USER})
    result = await hass.config_entries.subentries.async_configure(result["flow_id"], {"computer": PC, "name": "  ", "kind": "keys"})
    assert result["errors"] == {"name": "required"}
    result = await hass.config_entries.subentries.async_configure(result["flow_id"], {"computer": PC, "name": "F", "kind": "keys"})
    result = await hass.config_entries.subentries.async_configure(result["flow_id"], {"keys": "   "})
    assert result["type"] is FlowResultType.FORM and result["errors"] == {"keys": "required"}
    assert not entry.subentries


async def test_reconfigure_keeps_the_key(hass: HomeAssistant, mqtt_mock) -> None:
    entry = await ui_setup(hass)
    pc_online(hass)
    await hass.async_block_till_done()
    await add(hass, entry, {"name": "Toggle FPS", "kind": "keys"}, {"keys": "alt+r"})
    sub = subentry(entry, "toggle_fps")
    result = await hass.config_entries.subentries.async_init(
        (entry.entry_id, "action"), context={"source": SOURCE_RECONFIGURE, "subentry_id": sub.subentry_id}
    )
    assert result["step_id"] == "reconfigure"
    result = await hass.config_entries.subentries.async_configure(result["flow_id"], {"name": "FPS overlay", "kind": "keys"})
    assert result["step_id"] == "keys"
    result = await hass.config_entries.subentries.async_configure(result["flow_id"], {"keys": "alt+z"})
    await hass.async_block_till_done()
    assert result["type"] is FlowResultType.ABORT and result["reason"] == "reconfigure_successful"
    sub = entry.subentries[sub.subentry_id]
    assert sub.title == "FPS overlay" and sub.data["key"] == "toggle_fps"
    d = json.loads(published(mqtt_mock, "actions/toggle_fps/definition")[-1])
    assert d["name"] == "FPS overlay" and d["keys"] == "alt+z"
    state(hass, "toggle_fps", "pending")
    await hass.async_block_till_done()
    st = hass.states.get(entity(hass, "button", f"{PC}_toggle_fps_button"))
    assert st.attributes["action_name"] == "FPS overlay"


async def test_delete_clears_the_definition_and_entities(hass: HomeAssistant, mqtt_mock) -> None:
    entry = await ui_setup(hass)
    pc_online(hass)
    await hass.async_block_till_done()
    await add(hass, entry, {"name": "CPU", "kind": "info"}, {"mode": "cpu_temp"})
    assert entity(hass, "sensor", f"{PC}_cpu_sensor")
    # The broker hands the definition back (retained), as it does live.
    from test_doofer import fire

    fire(hass, "actions/cpu/definition", published(mqtt_mock, "actions/cpu/definition")[-1])
    await hass.async_block_till_done()
    hass.config_entries.async_remove_subentry(entry, subentry(entry, "cpu").subentry_id)
    await hass.async_block_till_done()
    assert published(mqtt_mock, "actions/cpu/definition")[-1] == ""
    assert entity(hass, "sensor", f"{PC}_cpu_sensor") is None
    assert entity(hass, "button", f"{PC}_cpu_button") is None


async def test_keys_are_unique_per_pc_across_yaml_and_ui(hass: HomeAssistant, mqtt_mock) -> None:
    entry = await ui_setup(hass, yaml_actions={"sleep": {"name": "Sleep", "kind": "power", "mode": "sleep"}})
    pc_online(hass)
    await hass.async_block_till_done()
    await add(hass, entry, {"name": "Sleep", "kind": "power"}, {"mode": "sleep"})
    await add(hass, entry, {"name": "Sleep", "kind": "power"}, {"mode": "sleep"})
    keys = sorted(s.data["key"] for s in entry.subentries.values())
    assert keys == ["sleep_2", "sleep_3"]
    assert new_key("Громкость 50%", set()) == "gromkost_50"  # transliterated
    assert new_key("!!!", set()) == "action"
    assert new_key("Steam Big Picture!", {"steam_big_picture"}) == "steam_big_picture_2"


async def test_yaml_and_ui_merge_and_yaml_wins_a_key(hass: HomeAssistant, mqtt_mock) -> None:
    ui = {"name": "Sleep from UI", "kind": "power", "mode": "sleep"}
    entry = await ui_setup(
        hass,
        yaml_actions={"sleep": {"name": "Sleep", "kind": "power", "mode": "sleep"}},
        subentries=[
            {"subentry_type": "action", "title": "Sleep from UI", "unique_id": f"{PC}_sleep", "data": {"computer": PC, "key": "sleep", "action": ui}},
            {"subentry_type": "action", "title": "Mute", "unique_id": f"{PC}_mute", "data": {"computer": PC, "key": "mute", "action": {"name": "Mute", "kind": "volume", "mode": "toggle_mute"}}},
        ],
    )
    assert json.loads(published(mqtt_mock, "actions/sleep/definition")[-1])["name"] == "Sleep"
    assert published(mqtt_mock, "actions/mute/definition")
    hub = hass.data[DOMAIN]["hub"]
    assert list(hub.configured[PC]) == ["sleep", "mute"]  # YAML first


async def test_add_action_needs_a_linked_pc(hass: HomeAssistant, mqtt_mock) -> None:
    entry = await ui_setup(hass)
    result = await hass.config_entries.subentries.async_init((entry.entry_id, "action"), context={"source": SOURCE_USER})
    assert result["type"] is FlowResultType.ABORT and result["reason"] == "no_computers"


async def test_choose_between_pcs(hass: HomeAssistant, mqtt_mock) -> None:
    from pytest_homeassistant_custom_component.common import async_fire_mqtt_message

    entry = await ui_setup(hass)
    pc_online(hass)
    async_fire_mqtt_message(hass, f"doofer/{OTHER}/info", json.dumps({"protocol": 1, "id": OTHER, "name": "Laptop"}))
    await hass.async_block_till_done()
    result = await hass.config_entries.subentries.async_init((entry.entry_id, "action"), context={"source": SOURCE_USER})
    result = await hass.config_entries.subentries.async_configure(result["flow_id"], {"computer": OTHER, "name": "Lock", "kind": "keys"})
    result = await hass.config_entries.subentries.async_configure(result["flow_id"], {"keys": "win+l"})
    await hass.async_block_till_done()
    assert subentry(entry, "lock").data["computer"] == OTHER
    calls = [c.args[0] for c in mqtt_mock.async_publish.call_args_list]
    assert f"doofer/{OTHER}/actions/lock/definition" in calls


async def test_a_level_chosen_each_press_gets_a_slider(hass: HomeAssistant, mqtt_mock) -> None:
    from test_doofer import answer_presses

    entry = await ui_setup(hass)
    pc_online(hass)
    await hass.async_block_till_done()
    await add(hass, entry, {"name": "Volume", "kind": "volume"}, {"mode": "set"})
    await add(hass, entry, {"name": "Volume 30", "kind": "volume"}, {"mode": "set", "level": 30})
    assert entity(hass, "number", f"{PC}_volume_30_number") is None  # a fixed level: only the button
    eid = entity(hass, "number", f"{PC}_volume_number")
    assert eid
    state(hass, "volume", "approved")
    await hass.async_block_till_done()
    st = hass.states.get(eid)
    assert st.state == "unknown" and st.attributes["min"] == 0 and st.attributes["max"] == 100
    task = hass.async_create_task(
        hass.services.async_call("number", "set_value", {"entity_id": eid, "value": 35}, blocking=True)
    )
    press = await answer_presses(hass, mqtt_mock, {"status": "ok", "output": "Volume 35"})
    await task
    assert press["key"] == "volume" and press["params"] == {"level": 35}
    assert hass.states.get(eid).state == "35.0"


async def test_changing_the_kind_changes_the_entities(hass: HomeAssistant, mqtt_mock) -> None:
    entry = await ui_setup(hass)
    pc_online(hass)
    await hass.async_block_till_done()
    await add(hass, entry, {"name": "Thing", "kind": "keys"}, {"keys": "f1"})
    assert entity(hass, "sensor", f"{PC}_thing_sensor") is None
    sub = subentry(entry, "thing")

    async def change(kind, details):
        result = await hass.config_entries.subentries.async_init(
            (entry.entry_id, "action"), context={"source": SOURCE_RECONFIGURE, "subentry_id": sub.subentry_id}
        )
        result = await hass.config_entries.subentries.async_configure(result["flow_id"], {"name": "Thing", "kind": kind})
        await hass.config_entries.subentries.async_configure(result["flow_id"], details)
        await hass.async_block_till_done()

    await change("info", {"mode": "cpu_temp"})
    assert entity(hass, "sensor", f"{PC}_thing_sensor") and entity(hass, "button", f"{PC}_thing_button")
    await change("info", {"mode": "screenshot"})
    assert entity(hass, "sensor", f"{PC}_thing_sensor") is None and entity(hass, "image", f"{PC}_thing_image")
    await change("volume", {"mode": "set"})
    assert entity(hass, "image", f"{PC}_thing_image") is None and entity(hass, "number", f"{PC}_thing_number")
    assert entity(hass, "button", f"{PC}_thing_button")


async def test_a_level_for_the_button_beside_the_slider(hass: HomeAssistant, mqtt_mock) -> None:
    from test_doofer import answer_presses

    entry = await ui_setup(hass)
    pc_online(hass)
    await hass.async_block_till_done()
    await add(hass, entry, {"name": "Volume", "kind": "volume"}, {"mode": "set", "press_level": 30})
    assert "press_params" not in json.loads(published(mqtt_mock, "actions/volume/definition")[-1])  # not the PC's business
    state(hass, "volume", "approved")
    await hass.async_block_till_done()
    assert entity(hass, "number", f"{PC}_volume_number")  # the slider stays
    bid = entity(hass, "button", f"{PC}_volume_button")
    assert hass.states.get(bid).attributes["needs_values"] is False
    task = hass.async_create_task(hass.services.async_call("button", "press", {"entity_id": bid}, blocking=True))
    press = await answer_presses(hass, mqtt_mock, {"status": "ok"})
    await task
    assert press["params"] == {"level": 30}
    # doofer.run without values (as the deck presses) takes the same level.
    mqtt_mock.async_publish.reset_mock()
    task = hass.async_create_task(
        hass.services.async_call(DOMAIN, "run", {"computer": PC, "action": "volume"}, blocking=True, return_response=True)
    )
    press = await answer_presses(hass, mqtt_mock, {"status": "ok"})
    await task
    assert press["params"] == {"level": 30}
    # Reconfigure shows it again.
    sub = subentry(entry, "volume")
    result = await hass.config_entries.subentries.async_init(
        (entry.entry_id, "action"), context={"source": SOURCE_RECONFIGURE, "subentry_id": sub.subentry_id}
    )
    result = await hass.config_entries.subentries.async_configure(result["flow_id"], {"name": "Volume", "kind": "volume"})
    suggested = {str(k): k.description.get("suggested_value") for k in result["data_schema"].schema if k.description}
    assert suggested.get("press_level") == 30


async def test_a_look_from_before_is_kept_on_reconfigure(hass: HomeAssistant, mqtt_mock) -> None:
    action = {"name": "Toggle FPS", "kind": "keys", "keys": "alt+r", "look": {"color": "red", "icon": "gamepad-2"}}
    entry = await ui_setup(
        hass,
        subentries=[{"subentry_type": "action", "title": "Toggle FPS", "unique_id": f"{PC}_toggle_fps", "data": {"computer": PC, "key": "toggle_fps", "action": action}}],
    )
    pc_online(hass)
    await hass.async_block_till_done()
    sub = subentry(entry, "toggle_fps")
    result = await hass.config_entries.subentries.async_init(
        (entry.entry_id, "action"), context={"source": SOURCE_RECONFIGURE, "subentry_id": sub.subentry_id}
    )
    result = await hass.config_entries.subentries.async_configure(result["flow_id"], {"name": "Toggle FPS", "kind": "keys"})
    assert "color" not in {str(k) for k in result["data_schema"].schema}  # the form no longer asks
    await hass.config_entries.subentries.async_configure(result["flow_id"], {"keys": "alt+z"})
    await hass.async_block_till_done()
    assert entry.subentries[sub.subentry_id].data["action"]["look"] == {"color": "red", "icon": "gamepad-2"}



async def test_a_window_switcher_needs_nothing_more(hass: HomeAssistant, mqtt_mock) -> None:
    entry = await ui_setup(hass)
    pc_online(hass)
    await hass.async_block_till_done()
    result = await hass.config_entries.subentries.async_init((entry.entry_id, "action"), context={"source": SOURCE_USER})
    result = await hass.config_entries.subentries.async_configure(result["flow_id"], {"computer": PC, "name": "Windows", "kind": "windows"})
    await hass.async_block_till_done()
    assert result["type"] is FlowResultType.CREATE_ENTRY  # no second step
    assert json.loads(published(mqtt_mock, "actions/windows/definition")[-1]) == {
        "name": "Windows", "kind": "windows", "timeout_seconds": 30,
    }
    assert entity(hass, "button", f"{PC}_windows_button")
    assert entity(hass, "sensor", f"{PC}_windows_sensor")
