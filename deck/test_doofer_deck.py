"""Tests of the deck's logic, without a deck: python3 -m unittest -v (in deck/)."""

import tempfile
import textwrap
import unittest
from pathlib import Path

import doofer_deck as cd


def action(id, name, kind="keys", computer_id=1, approved=True, params=None, look=None, power=None):
    a = {"id": id, "name": name, "kind": kind, "computer_id": computer_id, "computer": "Gaming PC",
         "approved": approved, "params": params or []}
    if look is not None:
        a["look"] = look
    if power is not None:
        a["power"] = power
    return a


class FakeApi:
    def __init__(self, actions=(), pages=(), online=True):
        self._actions, self._pages = list(actions), list(pages)
        self.online = online
        self.runs = []  # (key, params)
        self.answer = {"id": 1, "status": "ok", "done": True, "output": ""}
        self.later = []  # answers of GET /api/runs/{id}, in turn
        self.error = None

    def computers(self):
        return [{"id": 1, "name": "Gaming PC", "online": self.online}]

    def actions(self):
        return self._actions

    def pages(self):
        return self._pages

    def icons(self):
        return {"icons": {"moon": "<path d='m'/>"}, "kinds": {"keys": "<rect/>", "power": "<path d='p'/>"}}

    def run(self, b):
        if self.error:
            raise self.error
        self.runs.append((b.key, b.params))
        return dict(self.answer)

    def run_status(self, run_id):
        return self.later.pop(0)


class FakeSurface:
    def __init__(self):
        self.keys, self.bar, self.touch, self.writes = {}, None, None, 0

    def set_key(self, i, face):
        self.keys[i] = face
        self.writes += 1

    def set_bar(self, face):
        self.bar = face

    def set_touch(self, rgb):
        self.touch = rgb

    def set_brightness(self, percent):
        self.brightness = percent


class Clock:
    def __init__(self):
        self.t = 1000.0

    def __call__(self):
        return self.t


def controller(api, cfg=None, **kw):
    clock = Clock()
    woken = []
    ctl = cd.Controller(cfg or cd.Config(), api, FakeSurface(), clock=clock,
                        wake=lambda mac, b: woken.append(mac), spawn=lambda f, *a: f(*a), **kw)
    ctl.refresh_layout()
    ctl.refresh_computers()
    return ctl, clock, woken


def state(ctl, key):
    f = ctl.flash.get(key)
    return (f.state, f.text) if f else None


class Layout(unittest.TestCase):
    def test_order_and_look(self):
        bs = cd.buttons_from_api(
            [action(1, "Mute", "volume", look={"color": "blue", "icon": "", "page_id": "", "position": 3}),
             action(2, "Sleep", "power", power=True, look={"color": "", "icon": "moon", "page_id": "", "position": 1})],
            {})
        self.assertEqual([b.key for b in bs], ["2", "1"])  # by position
        self.assertEqual((bs[0].power, bs[0].color, bs[0].icon), (True, "gold", "moon"))

    def test_without_looks(self):
        bs = cd.buttons_from_api([action(1, "Sleep", "power"), action(2, "Temp", "info")], {})
        self.assertEqual([(b.color, b.power) for b in bs], [("gold", True), ("yellow", False)])

    def test_values_come_from_the_config(self):
        level = [{"name": "level", "type": "int"}]
        a = action("pc/volume", "Volume", "volume", params=level)
        a["key"] = "volume"
        bs = cd.buttons_from_api([action(2, "Volume", "volume", params=level), action(3, "Vol 2", "volume", params=level), a],
                                 {"2": {"level": 30}, "volume": {"level": 20}})
        self.assertEqual([(b.needs, b.params) for b in bs],
                         [(False, {"level": 30}), (True, None), (False, {"level": 20})])

    def test_values_set_in_home_assistant(self):
        # A level for the button set in HA: the deck presses without values
        # of its own, and HA fills them in.
        level = [{"name": "level", "type": "int"}]
        a = action("pc/volume", "Volume", "volume", params=level)
        a["needs_values"] = False
        b = cd.buttons_from_api([a], {})[0]
        self.assertEqual((b.needs, b.params), (False, None))

    def test_views_page_through_all_and_pages(self):
        bs = [cd.Button(key=str(i), name=f"k{i}", kind="keys", page_id="Games" if i < 3 else "") for i in range(10)]
        views = cd.build_views(bs, [{"id": "Games", "name": "Games"}, {"id": "Empty", "name": "Empty"}], [])
        self.assertEqual([(v.label, len(v.buttons)) for v in views], [("All 1/2", 8), ("All 2/2", 2), ("Games", 3)])
        views = cd.build_views(bs, [{"id": "Games", "name": "Games"}], [], nav="key")
        self.assertEqual([len(v.buttons) for v in views], [7, 3, 3])

    def test_nothing_yet_is_one_empty_screen(self):
        self.assertEqual([(v.label, v.buttons) for v in cd.build_views([], [], [])], [("All", [])])


class Presses(unittest.TestCase):
    def test_a_press_runs_and_shows_the_answer(self):
        api = FakeApi([action(1, "CPU", "info")])
        api.answer = {"id": 9, "status": "running", "done": False}
        api.later = [{"id": 9, "status": "ok", "done": True, "output": "52 °C\n"}]
        ctl, clock, _ = controller(api)
        ctl.press(0)
        self.assertEqual(api.runs, [("1", None)])
        self.assertEqual(state(ctl, "1"), ("ok", "52 °C"))
        self.assertEqual(ctl.message.text, "CPU: 52 °C")
        clock.t += 5
        ctl.tick()
        self.assertIsNone(state(ctl, "1"))

    def test_power_asks_for_a_second_press(self):
        api = FakeApi([action(1, "Sleep", "power")])
        ctl, clock, _ = controller(api)
        ctl.press(0)
        self.assertEqual((state(ctl, "1"), api.runs), (("armed", "Again?"), []))
        clock.t += cd.ARM_SECONDS + 1
        ctl.tick()
        ctl.press(0)  # too late: this is a first press again
        self.assertEqual(api.runs, [])
        clock.t += 1
        ctl.press(0)
        self.assertEqual(len(api.runs), 1)

    def test_offline_wakes_but_never_with_a_power_key(self):
        api = FakeApi([action(1, "Mute", "volume"), action(2, "Sleep", "power")], online=False)
        cfg = cd.Config(wake={"Gaming PC": "AA:BB:CC:DD:EE:FF"})
        ctl, clock, woken = controller(api, cfg)
        ctl.press(1)
        self.assertEqual((woken, state(ctl, "2")), ([], ("note", "Offline")))
        ctl.press(0)
        self.assertEqual((woken, state(ctl, "1"), api.runs), (["AA:BB:CC:DD:EE:FF"], ("waking", "Waking"), []))
        ctl.press(0)  # already waking
        self.assertEqual(len(woken), 1)
        api.online = True
        ctl.refresh_computers()
        self.assertIsNone(state(ctl, "1"))  # it's up: the key is itself again

    def test_offline_without_a_mac_just_says_so(self):
        ctl, _, woken = controller(FakeApi([action(1, "Mute")], online=False))
        ctl.press(0)
        self.assertEqual((woken, state(ctl, "1")), ([], ("note", "Offline")))

    def test_keys_that_cannot_run_do_not(self):
        api = FakeApi([action(1, "New", approved=False), action(2, "Vol", "volume", params=[{"name": "level"}])])
        ctl, _, _ = controller(api)
        ctl.press(0)
        ctl.press(1)
        ctl.press(5)  # an empty key
        self.assertEqual(api.runs, [])
        self.assertEqual(state(ctl, "1"), ("note", "Approve on PC"))
        self.assertEqual(state(ctl, "2"), ("note", "Needs a value"))

    def test_failures_are_shown_and_never_leave_a_key_running(self):
        api = FakeApi([action(1, "Lock")])
        api.answer = {"id": 2, "status": "failed", "done": True, "error": "The computer is offline, so nothing was run."}
        ctl, _, _ = controller(api)
        ctl.press(0)
        self.assertEqual(state(ctl, "1"), ("failed", "Failed"))
        self.assertIn("offline", ctl.message.text)
        api.error = cd.Unreachable("boom")
        ctl.press(0)
        self.assertEqual(state(ctl, "1"), ("failed", "No HA"))
        api.error = RuntimeError("bug")
        ctl.press(0)
        self.assertEqual(state(ctl, "1")[0], "failed")

    def test_touch_points_turn_pages(self):
        api = FakeApi([action(i, f"k{i}") for i in range(1, 11)])
        ctl, _, _ = controller(api)
        self.assertEqual((ctl.views[ctl.view].label, ctl.surface.touch), ("All 1/2", cd.TOUCH_LIT))
        ctl.press(cd.TOUCH_RIGHT)
        self.assertEqual(ctl.views[ctl.view].label, "All 2/2")
        ctl.press(0)
        self.assertEqual(api.runs[-1][0], "9")
        ctl.press(cd.TOUCH_RIGHT)
        self.assertEqual(ctl.views[ctl.view].label, "All 1/2")
        ctl.press(cd.TOUCH_LEFT)
        ctl.refresh_layout()  # a refresh keeps the screen
        self.assertEqual(ctl.views[ctl.view].label, "All 2/2")

    def test_the_last_key_pages_without_touch_points(self):
        api = FakeApi([action(i, f"k{i}") for i in range(1, 11)])
        ctl, _, _ = controller(api, cd.Config(nav="key"))
        self.assertEqual(ctl.surface.keys[7][0], "next")
        ctl.press(7)
        self.assertEqual((ctl.views[ctl.view].label, api.runs), ("All 2/2", []))

    def test_a_key_is_drawn_again_only_when_it_changes(self):
        ctl, _, _ = controller(FakeApi([action(1, "Mute")]))
        self.assertEqual(sorted(ctl.surface.keys), list(range(cd.KEYS)))  # empty places are drawn too
        self.assertIsNone(ctl.surface.keys[1])
        before = ctl.surface.writes
        ctl.refresh_computers()
        ctl.tick()
        self.assertEqual(ctl.surface.writes, before)

    def test_extra_keys(self):
        calls = []
        api = FakeApi([action(1, "Mute")], online=False)
        cfg = cd.Config(wake={"1": "aa-bb-cc-dd-ee-ff"},
                        keys=[cd.ExtraKey(name="Wake PC", wake="Gaming PC"), cd.ExtraKey(name="Lamp", ha="light.toggle", data={"entity_id": "light.desk"})],
                        ha_url="http://ha:8123")
        with tempfile.TemporaryDirectory() as d:
            cfg.ha_token_file = str(Path(d) / "ha")
            Path(cfg.ha_token_file).write_text("secret\n")
            ctl, _, woken = controller(api, cfg, ha=lambda *a: calls.append(a))
            ctl.press(1)
            ctl.press(2)
        self.assertEqual(woken, ["aa-bb-cc-dd-ee-ff"])  # found by the computer's id
        self.assertEqual(calls, [("http://ha:8123", "secret", "light.toggle", {"entity_id": "light.desk"})])
        self.assertEqual(state(ctl, "x1"), ("ok", "Done"))


class FakeResponse:
    def __init__(self, status, data):
        self.status_code, self._data = status, data

    def json(self):
        return self._data


class FakeSession:
    """requests.Session as Home Assistant answers it."""

    def __init__(self, states, response=None):
        self.headers, self.states, self.response, self.calls = {}, states, response, []

    def request(self, method, url, json=None, timeout=None):
        self.calls.append((method, url, json))
        if url.endswith("/api/states"):
            return FakeResponse(200, self.states)
        if "/api/services/doofer/run" in url:
            return FakeResponse(200, {"changed_states": [], "service_response": self.response})
        return FakeResponse(404, {"message": "no"})


PC = "3f9c0a7d1e2b4c58"
HA_STATES = [
    {"entity_id": "binary_sensor.gaming_pc_online", "state": "on",
     "attributes": {"doofer_computer": PC, "computer_name": "Gaming PC", "device_class": "connectivity"}},
    {"entity_id": "button.gaming_pc_sleep", "state": "unknown",
     "attributes": {"doofer_computer": PC, "computer_name": "Gaming PC", "action_name": "Sleep", "key": "sleep",
                    "kind": "power", "power": True, "state": "approved", "params": [], "needs_values": False,
                    "look": {"icon": "moon", "page": "Night", "position": 1}}},
    {"entity_id": "button.gaming_pc_volume", "state": "unknown",
     "attributes": {"doofer_computer": PC, "computer_name": "Gaming PC", "action_name": "Volume", "key": "volume",
                    "kind": "volume", "power": False, "state": "pending", "needs_values": True,
                    "params": [{"name": "level", "type": "int", "min": 0, "max": 100}],
                    "look": {"position": 0}}},
    {"entity_id": "button.something_else", "state": "unknown", "attributes": {"friendly_name": "Not Doofer"}},
    {"entity_id": "light.desk", "state": "on", "attributes": {}},
]


def ha_api(response=None):
    api = cd.Api("http://ha:8123", "token")
    api.session = FakeSession(HA_STATES, response)
    return api


class HomeAssistant(unittest.TestCase):
    def test_reads_the_doofer_entities(self):
        api = ha_api()
        self.assertEqual(api.computers(), [{"id": PC, "name": "Gaming PC", "online": True}])
        acts = api.actions()
        self.assertEqual([(a["id"], a["name"], a["approved"], a["power"]) for a in acts],
                         [(f"{PC}/sleep", "Sleep", True, True), (f"{PC}/volume", "Volume", False, False)])
        self.assertEqual(acts[0]["look"], {"color": "", "icon": "moon", "page_id": "Night", "position": 1})
        self.assertEqual(api.pages(), [{"id": "Night", "name": "Night"}])
        bs = cd.buttons_from_api(acts, {})
        self.assertEqual([(b.key, b.needs, b.computer_id) for b in bs], [(f"{PC}/volume", True, PC), (f"{PC}/sleep", False, PC)])
        self.assertTrue(api.icons()["icons"].get("moon"))  # the bundled icons

    def test_a_press_is_doofer_run(self):
        api = ha_api({"run_id": "r1", "status": "ok", "output": "52 °C\n", "error": "", "exit_code": 0, "image": False})
        b = cd.Button(key=f"{PC}/volume", name="Volume", kind="volume", params={"level": 30})
        run = api.run(b)
        method, url, body = api.session.calls[-1]
        self.assertEqual((method, url), ("POST", "http://ha:8123/api/services/doofer/run?return_response"))
        self.assertEqual(body, {"computer": PC, "action": "volume", "wait": cd.RUN_WAIT, "params": {"level": 30}})
        self.assertEqual((run["done"], run["status"], run["output"]), (True, "ok", "52 °C\n"))
        api.session.response = {"status": "timeout", "error": "x"}
        self.assertEqual(api.run(b)["status"], "failed")

    def test_the_controller_over_home_assistant(self):
        api = ha_api({"run_id": "r1", "status": "failed", "error": "Refused by the PC: this version of the action was not approved here"})
        ctl, _, _ = controller(api)
        self.assertEqual([b.name for b in ctl.views[0].buttons], ["Volume", "Sleep"])
        ctl.press(0)  # pending: not sent
        self.assertEqual(state(ctl, f"{PC}/volume"), ("note", "Approve on PC"))
        self.assertFalse([c for c in api.session.calls if c[0] == "POST"])


class Sleep(unittest.TestCase):
    def test_it_goes_dark_and_the_waking_press_runs_nothing(self):
        api = FakeApi([action(i, f"k{i}") for i in range(1, 11)])  # two screens: the touch points glow
        ctl, clock, _ = controller(api, cd.Config(sleep_after=300, brightness=60))
        clock.t += 299
        ctl.tick()
        self.assertFalse(ctl.asleep)
        clock.t += 1
        ctl.tick()
        self.assertEqual((ctl.asleep, ctl.surface.brightness, ctl.surface.touch), (True, 0, (0, 0, 0)))
        ctl.press(0)
        self.assertEqual((ctl.asleep, ctl.surface.brightness, ctl.surface.touch, api.runs), (False, 60, cd.TOUCH_LIT, []))
        ctl.press(0)  # awake: this one runs
        self.assertEqual(len(api.runs), 1)

    def test_a_press_keeps_it_awake(self):
        api = FakeApi([action(1, "Sleep", "power")])
        ctl, clock, _ = controller(api, cd.Config(sleep_after=60))
        clock.t += 50
        ctl.press(0)  # armed, waiting for the second press
        clock.t += 59
        ctl.tick()
        self.assertFalse(ctl.asleep)
        clock.t += 61
        ctl.tick()
        self.assertTrue(ctl.asleep)

    def test_never_with_zero(self):
        ctl, clock, _ = controller(FakeApi([action(1, "Mute")]), cd.Config(sleep_after=0))
        clock.t += 10 ** 6
        ctl.tick()
        self.assertFalse(ctl.asleep)


class Bits(unittest.TestCase):
    def test_magic_packet(self):
        p = cd.magic_packet("AA:bb:CC:dd:EE:ff")
        self.assertEqual(len(p), 102)
        self.assertEqual(p[:12], b"\xff" * 6 + bytes.fromhex("aabbccddeeff"))
        for bad in ("aa:bb:cc", "zz:bb:cc:dd:ee:ff", "aabbccddeeff00"):
            with self.assertRaises(ValueError):
                cd.magic_packet(bad)

    def test_config(self):
        with tempfile.TemporaryDirectory() as d:
            p = Path(d) / "config.yaml"
            p.write_text(textwrap.dedent("""\
                wake:
                  Gaming PC: "AA:BB:CC:DD:EE:FF"
                params:
                  2: {level: 30}
                keys:
                  - name: Lamp
                    ha: light.toggle
                    data: {entity_id: light.desk}
                home_assistant:
                  url: http://ha:8123/
                """))
            cfg = cd.load_config(str(p))
            self.assertEqual((cfg.params, cfg.ha_url), ({"2": {"level": 30}}, "http://ha:8123"))
            self.assertEqual(cfg.keys[0].data, {"entity_id": "light.desk"})
            p.write_text("wake: {PC: 'not a mac'}\n")
            with self.assertRaises(ValueError):
                cd.load_config(str(p))
            p.write_text("keys: [{name: Both, wake: PC, ha: light.toggle}]\n")
            with self.assertRaises(ValueError):
                cd.load_config(str(p))
        self.assertEqual(cd.load_config(str(Path(d) / "missing.yaml")).ha_url, "")

    def test_drawing_does_not_fail(self):
        try:
            import PIL  # noqa: F401
        except ImportError:
            self.skipTest("no Pillow")
        faces = [None, ("next", "Games"),
                 ("A rather long name for a key", "keys", "red", "", False, True, False, True, "", ""),
                 ("Sleep", "power", "gold", "", True, True, False, True, "armed", "Again?"),
                 ("New", "script", "purple", "", False, False, False, False, "", ""),
                 ("Supercalifragilistic", "info", "yellow", "", False, True, True, True, "ok", "52 °C")]
        for face in faces:
            self.assertEqual(cd.render_key(face).size, (96, 96))
        bar = cd.render_bar(((("Gaming PC", True), ("Laptop", False)), "All 1/2", True, "CPU: 52 °C", ""))
        self.assertEqual(bar.size, (248, 58))
        draw = __import__("PIL.ImageDraw", fromlist=["Draw"]).Draw(bar)
        fnt = cd.font(13, True)
        ellipsis = cd.plain("…", fnt)
        lines = cd.fit(draw, "Supercalifragilisticexpialidocious and more", fnt, 80, 2)
        self.assertTrue(lines[0].endswith(ellipsis) and lines[1] == "and more", lines)  # a long word is clipped
        lines = cd.fit(draw, "one two three four five six seven eight nine ten", fnt, 80, 2)
        self.assertTrue(len(lines) == 2 and lines[-1].endswith(ellipsis), lines)  # too many words
        self.assertTrue(all(draw.textlength(line, font=fnt) <= 80 for line in lines), lines)


if __name__ == "__main__":
    unittest.main()
