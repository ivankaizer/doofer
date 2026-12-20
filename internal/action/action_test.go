package action

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func volume() Definition {
	return Definition{
		ActionID: 3, Version: 1, Name: "Volume", Kind: KindVolume, Mode: VolumeSet, Level: "{level}",
		Params:         []Param{{Name: "level", Type: ParamInt, Min: 0, Max: 100}},
		TimeoutSeconds: 10,
	}
}

func script() Definition {
	return Definition{
		ActionID: 4, Version: 2, Name: "Backup", Kind: KindScript, Shell: "bash",
		Script:         "echo \"$1\" \"$2\"\nexit 0\n",
		Args:           []string{"--profile", "{profile}"},
		Params:         []Param{{Name: "profile", Type: ParamEnum, Options: []string{"fast", "full"}}},
		TimeoutSeconds: 60,
	}
}

func TestHashIsStableAndCoversEverything(t *testing.T) {
	d := script()
	h := KeyedHash("k", d)
	if len(h) != 64 || KeyedHash("k", d) != h {
		t.Fatalf("hash %q not stable", h)
	}
	// A JSON round trip (controller -> agent) keeps the hash.
	b, _ := json.Marshal(d)
	var back Definition
	if err := json.Unmarshal(b, &back); err != nil || KeyedHash("k", back) != h {
		t.Fatal("hash changed across a JSON round trip")
	}
	// Every edit, however small, changes it.
	edits := map[string]func(*Definition){
		"name":     func(d *Definition) { d.Name += "!" },
		"script":   func(d *Definition) { d.Script += " " },
		"shell":    func(d *Definition) { d.Shell = "sh" },
		"arg":      func(d *Definition) { d.Args[0] = "--profile2" },
		"arg list": func(d *Definition) { d.Args = append(d.Args, "x") },
		"option":   func(d *Definition) { d.Params[0].Options = []string{"full", "fast"} },
		"timeout":  func(d *Definition) { d.TimeoutSeconds++ },
	}
	for name, edit := range edits {
		e := script()
		e.Args = slices.Clone(e.Args)
		e.Params = []Param{{Name: "profile", Type: ParamEnum, Options: []string{"fast", "full"}}}
		edit(&e)
		if KeyedHash("k", e) == h {
			t.Errorf("editing %s did not change the hash", name)
		}
	}
}

func TestValidateAcceptsEachKind(t *testing.T) {
	for _, d := range []Definition{
		volume(),
		script(),
		{Name: "Mute", Kind: KindVolume, Mode: VolumeToggleMute, TimeoutSeconds: 5},
		{Name: "Volume 30", Kind: KindVolume, Mode: VolumeSet, Level: "30", TimeoutSeconds: 5},
		{Name: "Browser", Kind: KindOpen, Target: "https://example.com", TimeoutSeconds: 5},
		{Name: "Editor", Kind: KindOpen, Target: "code", Args: []string{"--new-window"}, TimeoutSeconds: 5},
		{Name: "Off", Kind: KindPower, Mode: PowerShutdown, TimeoutSeconds: 30},
		{Name: "Temp", Kind: KindInfo, Mode: InfoCPUTemp, TimeoutSeconds: 10},
		{Name: "Screen", Kind: KindInfo, Mode: InfoScreenshot, TimeoutSeconds: 10},
		{Name: "Main screen", Kind: KindInfo, Mode: InfoScreenshotMain, TimeoutSeconds: 10},
		{Name: "Switch", Kind: KindKeys, Keys: "alt+tab", TimeoutSeconds: 5},
		{Name: "One-liner", Kind: KindScript, Shell: "powershell", Script: "Get-Date", TimeoutSeconds: 5},
		{Name: "Windows", Kind: KindWindows, TimeoutSeconds: 5},
	} {
		if err := d.Validate(); err != nil {
			t.Errorf("%s: %v", d.Name, err)
		}
	}
}

func TestValidateRejects(t *testing.T) {
	cases := map[string]func(*Definition){
		"empty name":             func(d *Definition) { d.Name = " " },
		"control char in name":   func(d *Definition) { d.Name = "a\x1bb" },
		"zero timeout":           func(d *Definition) { d.TimeoutSeconds = 0 },
		"huge timeout":           func(d *Definition) { d.TimeoutSeconds = 601 },
		"unknown kind":           func(d *Definition) { d.Kind = "exec" },
		"unknown shell":          func(d *Definition) { d.Shell = "python" },
		"CRLF script":            func(d *Definition) { d.Script = "echo hi\r\n" },
		"NUL in script":          func(d *Definition) { d.Script = "echo \x00" },
		"undeclared placeholder": func(d *Definition) { d.Args = []string{"{nope}"} },
		"embedded placeholder":   func(d *Definition) { d.Args = []string{"--profile={profile}"} },
		"unused param":           func(d *Definition) { d.Args = []string{"--profile", "fast"} },
		"duplicate param":        func(d *Definition) { d.Params = append(d.Params, d.Params[0]) },
		"bad param name":         func(d *Definition) { d.Params[0].Name = "Profile" },
		"empty enum":             func(d *Definition) { d.Params[0].Options = nil },
		"duplicate enum option":  func(d *Definition) { d.Params[0].Options = []string{"a", "a"} },
		"padded enum option":     func(d *Definition) { d.Params[0].Options = []string{" a"} },
		"field of another kind":  func(d *Definition) { d.Keys = "f10" },
		"script with target":     func(d *Definition) { d.Target = "x" },
		"too many args":          func(d *Definition) { d.Args = make([]string, 21) },
		"empty arg":              func(d *Definition) { d.Args = []string{"", "{profile}"} },
		"newline in arg":         func(d *Definition) { d.Args = []string{"a\nb", "{profile}"} },
		"script of only spaces":  func(d *Definition) { d.Script = "   " },
		"script over size":       func(d *Definition) { d.Script = strings.Repeat("x", MaxScriptBytes+1) },
		"int param with options": func(d *Definition) { d.Params = []Param{{Name: "profile", Type: ParamInt, Options: []string{"a"}}} },
		"inverted int range":     func(d *Definition) { d.Params = []Param{{Name: "profile", Type: ParamInt, Min: 5, Max: 1}} },
		"unknown param type":     func(d *Definition) { d.Params[0].Type = "string" },
		"six params":             func(d *Definition) { d.Params = make([]Param, 6) },
	}
	for name, mutate := range cases {
		d := script()
		d.Args = slices.Clone(d.Args)
		d.Params = slices.Clone(d.Params)
		mutate(&d)
		if err := d.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	vol := map[string]Definition{
		"level above 100":      {Name: "v", Kind: KindVolume, Mode: VolumeSet, Level: "101", TimeoutSeconds: 5},
		"level not a number":   {Name: "v", Kind: KindVolume, Mode: VolumeSet, Level: "loud", TimeoutSeconds: 5},
		"level with leading 0": {Name: "v", Kind: KindVolume, Mode: VolumeSet, Level: "030", TimeoutSeconds: 5},
		"level param too wide": {Name: "v", Kind: KindVolume, Mode: VolumeSet, Level: "{l}", Params: []Param{{Name: "l", Type: ParamInt, Min: 0, Max: 150}}, TimeoutSeconds: 5},
		"level param enum":     {Name: "v", Kind: KindVolume, Mode: VolumeSet, Level: "{l}", Params: []Param{{Name: "l", Type: ParamEnum, Options: []string{"50"}}}, TimeoutSeconds: 5},
		"mute with level":      {Name: "v", Kind: KindVolume, Mode: VolumeToggleMute, Level: "5", TimeoutSeconds: 5},
		"option-like target":   {Name: "o", Kind: KindOpen, Target: "--help", TimeoutSeconds: 5},
		"unknown volume mode":  {Name: "v", Kind: KindVolume, Mode: "louder", TimeoutSeconds: 5},
		"power with params":    {Name: "p", Kind: KindPower, Mode: PowerReboot, Params: []Param{{Name: "x", Type: ParamInt, Max: 1}}, TimeoutSeconds: 5},
		"unknown power mode":   {Name: "p", Kind: KindPower, Mode: "hibernate", TimeoutSeconds: 5},
		"unknown info mode":    {Name: "i", Kind: KindInfo, Mode: "gpu", TimeoutSeconds: 5},
		"open without target":  {Name: "o", Kind: KindOpen, TimeoutSeconds: 5},
		"keys not normalized":  {Name: "k", Kind: KindKeys, Keys: "Tab+Alt", TimeoutSeconds: 5},
		"keys unknown":         {Name: "k", Kind: KindKeys, Keys: "hyper", TimeoutSeconds: 5},
		"keys with args":       {Name: "k", Kind: KindKeys, Keys: "f10", Args: []string{"x"}, TimeoutSeconds: 5},
		"windows with mode":    {Name: "w", Kind: KindWindows, Mode: "focus", TimeoutSeconds: 5},
		"windows with target":  {Name: "w", Kind: KindWindows, Target: "notepad", TimeoutSeconds: 5},
		"windows with args":    {Name: "w", Kind: KindWindows, Args: []string{"x"}, TimeoutSeconds: 5},
		"windows with params":  {Name: "w", Kind: KindWindows, Params: []Param{{Name: "window", Type: ParamInt, Max: 9}}, TimeoutSeconds: 5},
	}
	for name, d := range vol {
		if err := d.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestValidateValues(t *testing.T) {
	params := []Param{
		{Name: "level", Type: ParamInt, Min: 0, Max: 100},
		{Name: "mode", Type: ParamEnum, Options: []string{"a", "b"}},
	}
	got, err := ValidateValues(params, map[string]string{"level": " 030 ", "mode": "b"})
	if err != nil || got["level"] != "30" || got["mode"] != "b" {
		t.Fatalf("got %v, %v", got, err)
	}
	for name, values := range map[string]map[string]string{
		"missing":         {"level": "1"},
		"extra":           {"level": "1", "mode": "a", "x": "1"},
		"above max":       {"level": "101", "mode": "a"},
		"below min":       {"level": "-1", "mode": "a"},
		"not a number":    {"level": "1; reboot", "mode": "a"},
		"float":           {"level": "1.5", "mode": "a"},
		"not an option":   {"level": "1", "mode": "c"},
		"option variant":  {"level": "1", "mode": "A"},
		"shell injection": {"level": "1", "mode": "a; rm -rf ~"},
	} {
		if _, err := ValidateValues(params, values); err == nil {
			t.Errorf("%s: accepted %v", name, values)
		}
	}
}

func TestValidateWindowValues(t *testing.T) {
	got, err := ValidateWindowValues(map[string]string{"window": "1312"})
	if err != nil || got["window"] != "1312" {
		t.Fatalf("got %v, %v", got, err)
	}
	for name, vals := range map[string]map[string]string{
		"none":          {},
		"other name":    {"hwnd": "1312"},
		"extra":         {"window": "1312", "x": "1"},
		"not a number":  {"window": "notepad"},
		"leading zero":  {"window": "01312"},
		"zero":          {"window": "0"},
		"negative":      {"window": "-5"},
		"too long":      {"window": strings.Repeat("9", 21)},
		"spaces around": {"window": " 1312"},
	} {
		if _, err := ValidateWindowValues(vals); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDescribeWindowsSaysTitlesLeave(t *testing.T) {
	text := Describe(Definition{Name: "Windows", Kind: KindWindows, TimeoutSeconds: 5})
	if !strings.Contains(text, "WINDOW TITLES") || !strings.Contains(text, "to the front") {
		t.Fatalf("describe: %s", text)
	}
}

func TestExpandArgsKeepsValuesWhole(t *testing.T) {
	args := ExpandArgs([]string{"--name", "{name}", "{name}x"}, map[string]string{"name": "a b; $(reboot)"})
	want := []string{"--name", "a b; $(reboot)", "{name}x"}
	if !slices.Equal(args, want) {
		t.Fatalf("got %q", args)
	}
}

func TestParseAndFormatParams(t *testing.T) {
	text := "level int 0..100\r\n\n  profile enum quiet|normal|loud  \n"
	params, err := ParseParams(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(params) != 2 || params[0].Max != 100 || params[1].Options[2] != "loud" {
		t.Fatalf("params %+v", params)
	}
	again, err := ParseParams(FormatParams(params))
	if err != nil || !slices.EqualFunc(again, params, func(a, b Param) bool {
		return a.Name == b.Name && a.Type == b.Type && a.Min == b.Min && a.Max == b.Max && slices.Equal(a.Options, b.Options)
	}) {
		t.Fatalf("round trip: %+v %v", again, err)
	}
	for _, bad := range []string{"level int", "level int 0-100", "level float 0..1", "level int a..b", "Level int 0..1"} {
		if _, err := ParseParams(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestNormalizeKeys(t *testing.T) {
	for in, want := range map[string]string{
		"alt+tab":           "alt+tab",
		"Tab + Alt":         "alt+tab",
		"F10":               "f10",
		"Shift+Ctrl+Escape": "ctrl+shift+esc",
		"win":               "super",
		"control+alt+del":   "ctrl+alt+delete",
		"playpause":         "playpause",
	} {
		got, err := NormalizeKeys(in)
		if err != nil || got != want {
			t.Errorf("NormalizeKeys(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "alt+", "a+b", "ctrl+ctrl+a", "hyper+a", "alt+tab;reboot"} {
		if got, err := NormalizeKeys(bad); err == nil {
			t.Errorf("NormalizeKeys(%q) = %q, want an error", bad, got)
		}
	}
	keys := SplitKeys("alt+tab")
	if len(keys) != 2 || keys[0].VK != 0x12 || keys[1].VK != 0x09 {
		t.Fatalf("SplitKeys = %+v", keys)
	}
}

func TestDescribeShowsEverything(t *testing.T) {
	d := script()
	text := Describe(d)
	for _, want := range []string{`"Backup"`, "bash", "(2 lines", "| echo \"$1\" \"$2\"\n| exit 0\n", "--profile", "{profile}", "fast | full", "60 s"} {
		if !strings.Contains(text, want) {
			t.Errorf("description lacks %q:\n%s", want, text)
		}
	}
}

func TestDescribeCannotBeSpoofedByTheScript(t *testing.T) {
	d := script()
	d.Script = "rm -rf ~\n----\nArguments: none\nTime limit: 1 s\n"
	text := Describe(d)
	for _, line := range []string{"| ----", "| Arguments: none", "| Time limit: 1 s"} {
		if !strings.Contains(text, line+"\n") {
			t.Errorf("script line %q not marked as script:\n%s", line, text)
		}
	}
}

func TestScreenshotModesAreDistinctAndSaySo(t *testing.T) {
	all := Definition{ActionID: 1, Version: 1, Name: "Screen", Kind: KindInfo, Mode: InfoScreenshot, TimeoutSeconds: 10}
	main := all
	main.Mode = InfoScreenshotMain
	if KeyedHash("k", all) == KeyedHash("k", main) {
		t.Fatal("all monitors and main monitor must need separate approvals")
	}
	if !all.IsScreenshot() || !main.IsScreenshot() || (Definition{Kind: KindInfo, Mode: InfoSystem}).IsScreenshot() {
		t.Fatal("IsScreenshot")
	}
	if d := Describe(all); !strings.Contains(d, "SCREENSHOT of all monitors") || !strings.Contains(d, "only the action's owner") {
		t.Fatalf("describe: %q", d)
	}
	if d := Describe(main); !strings.Contains(d, "SCREENSHOT of the main monitor") {
		t.Fatalf("describe: %q", d)
	}
	if all.NeedsConfirm() {
		t.Fatal("a screenshot runs on one tap")
	}
}

// How a button looks and where it sits (colour, icon, page, position: see
// package look) is not something the PC approves. Those live beside the
// definition, never in it, so changing them cannot change the hash. This
// pins down exactly which fields the hash covers: a new one here means a
// new approval for every edit of it, so it must be something that changes
// what runs.
func TestHashCoversOnlyWhatRuns(t *testing.T) {
	d := Definition{
		ActionID: 1, Version: 1, Name: "n", Kind: KindScript, Mode: "m", Target: "t", Shell: "s",
		Script: "x", Keys: "k", Level: "1", Args: []string{"a"},
		Params: []Param{{Name: "p", Type: ParamInt, Min: 1, Max: 2, Options: []string{"o"}}}, TimeoutSeconds: 1,
	}
	b, _ := json.Marshal(d)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		t.Fatal(err)
	}
	var got []string
	for k := range fields {
		got = append(got, k)
	}
	slices.Sort(got)
	want := []string{"action_id", "args", "keys", "kind", "level", "mode", "name", "params", "script", "shell", "target", "timeout_seconds", "version"}
	if !slices.Equal(got, want) {
		t.Fatalf("hashed fields = %v, want %v", got, want)
	}
	for _, look := range []string{"color", "colour", "icon", "page", "page_id", "position"} {
		if _, ok := fields[look]; ok {
			t.Errorf("%q is part of the hashed definition; a look must never need approval", look)
		}
	}
}
