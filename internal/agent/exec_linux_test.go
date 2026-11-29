//go:build linux

package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ivankaizer/doofer/internal/action"
)

// planner returns an executor whose PATH contains exactly tools and whose
// environment is env. Plans are only built, never executed.
func planner(tools []string, env map[string]string) *Executor {
	return &Executor{
		LookPath: func(name string) (string, error) {
			if slices.Contains(tools, name) {
				return "/usr/bin/" + name, nil
			}
			return "", errors.New("not found")
		},
		Getenv: func(k string) string { return env[k] },
	}
}

func mustPlan(t *testing.T, e *Executor, d action.Definition, values map[string]string) plan {
	t.Helper()
	if err := d.Validate(); err != nil {
		t.Fatalf("definition invalid: %v", err)
	}
	p, err := e.Plan(d, values)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	return p
}

// Power actions are planned here, never executed (the test machine must not
// reboot).
func TestPowerPlans(t *testing.T) {
	e := planner([]string{"systemctl"}, nil)
	for mode, verb := range map[string]string{
		action.PowerShutdown: "poweroff",
		action.PowerReboot:   "reboot",
		action.PowerSleep:    "suspend",
	} {
		p := mustPlan(t, e, action.Definition{Name: "p", Kind: action.KindPower, Mode: mode, TimeoutSeconds: 10}, nil)
		if !slices.Equal(p.Argv, []string{"/usr/bin/systemctl", verb}) || !p.ReportFirst {
			t.Errorf("%s: plan %+v", mode, p)
		}
	}
}

func TestVolumePlans(t *testing.T) {
	set := action.Definition{Name: "v", Kind: action.KindVolume, Mode: action.VolumeSet, Level: "{level}",
		Params: []action.Param{{Name: "level", Type: action.ParamInt, Min: 0, Max: 100}}, TimeoutSeconds: 5}
	mute := action.Definition{Name: "m", Kind: action.KindVolume, Mode: action.VolumeToggleMute, TimeoutSeconds: 5}
	values := map[string]string{"level": "30"}

	cases := []struct {
		tools []string
		def   action.Definition
		want  []string
	}{
		{[]string{"wpctl", "pactl", "amixer"}, set, []string{"/usr/bin/wpctl", "set-volume", "@DEFAULT_AUDIO_SINK@", "30%"}},
		{[]string{"pactl", "amixer"}, set, []string{"/usr/bin/pactl", "set-sink-volume", "@DEFAULT_SINK@", "30%"}},
		{[]string{"amixer"}, set, []string{"/usr/bin/amixer", "sset", "Master", "30%"}},
		{[]string{"wpctl"}, mute, []string{"/usr/bin/wpctl", "set-mute", "@DEFAULT_AUDIO_SINK@", "toggle"}},
		{[]string{"pactl"}, mute, []string{"/usr/bin/pactl", "set-sink-mute", "@DEFAULT_SINK@", "toggle"}},
	}
	for _, tc := range cases {
		p := mustPlan(t, planner(tc.tools, nil), tc.def, values)
		if !slices.Equal(p.Argv, tc.want) {
			t.Errorf("tools %v: argv %q, want %q", tc.tools, p.Argv, tc.want)
		}
	}
	if _, err := planner(nil, nil).Plan(set, values); err == nil {
		t.Error("no volume tool: want an error")
	}
}

func TestKeyPlans(t *testing.T) {
	d := action.Definition{Name: "k", Kind: action.KindKeys, Keys: "alt+tab", TimeoutSeconds: 5}
	x := mustPlan(t, planner([]string{"xdotool"}, map[string]string{"DISPLAY": ":0"}), d, nil)
	if !slices.Equal(x.Argv, []string{"/usr/bin/xdotool", "key", "--clearmodifiers", "alt+Tab"}) {
		t.Errorf("xdotool argv %q", x.Argv)
	}
	w := mustPlan(t, planner([]string{"wtype", "xdotool"}, map[string]string{"WAYLAND_DISPLAY": "wayland-0"}), d, nil)
	if !slices.Equal(w.Argv, []string{"/usr/bin/wtype", "-M", "alt", "-k", "Tab", "-m", "alt"}) {
		t.Errorf("wtype argv %q", w.Argv)
	}
	f10 := mustPlan(t, planner([]string{"xdotool"}, map[string]string{"DISPLAY": ":0"}),
		action.Definition{Name: "k", Kind: action.KindKeys, Keys: "f10", TimeoutSeconds: 5}, nil)
	if f10.Argv[3] != "F10" {
		t.Errorf("f10 argv %q", f10.Argv)
	}
	if _, err := planner([]string{"xdotool"}, nil).Plan(d, nil); err == nil || !strings.Contains(err.Error(), "DISPLAY") {
		t.Errorf("no display: err %v", err)
	}
}

func TestOpenPlans(t *testing.T) {
	url := mustPlan(t, planner([]string{"xdg-open"}, nil),
		action.Definition{Name: "o", Kind: action.KindOpen, Target: "https://example.com", TimeoutSeconds: 5}, nil)
	if !slices.Equal(url.Argv, []string{"/usr/bin/xdg-open", "https://example.com"}) || !url.Detach {
		t.Errorf("url plan %+v", url)
	}
	app := mustPlan(t, planner([]string{"firefox"}, nil),
		action.Definition{Name: "o", Kind: action.KindOpen, Target: "firefox", Args: []string{"--new-window", "{page}"},
			Params: []action.Param{{Name: "page", Type: action.ParamEnum, Options: []string{"about:blank"}}}, TimeoutSeconds: 5},
		map[string]string{"page": "about:blank"})
	if !slices.Equal(app.Argv, []string{"/usr/bin/firefox", "--new-window", "about:blank"}) || !app.Detach {
		t.Errorf("app plan %+v", app)
	}
	if _, err := planner(nil, nil).Plan(action.Definition{Name: "o", Kind: action.KindOpen, Target: "nope", TimeoutSeconds: 5}, nil); err == nil {
		t.Error("missing program: want an error")
	}
}

func TestScriptPlans(t *testing.T) {
	ps := mustPlan(t, planner([]string{"pwsh"}, nil),
		action.Definition{Name: "s", Kind: action.KindScript, Shell: "powershell", Script: "Get-Date", Args: []string{"x"}, TimeoutSeconds: 5}, nil)
	if ps.Argv[0] != "/usr/bin/pwsh" || ps.ScriptExt != ".ps1" || !slices.Contains(ps.Argv, "-File") || ps.Argv[len(ps.Argv)-1] != "x" {
		t.Errorf("powershell plan %+v", ps)
	}
	if _, err := planner(nil, nil).Plan(action.Definition{Name: "s", Kind: action.KindScript, Shell: "bash", Script: "true", TimeoutSeconds: 5}, nil); err == nil {
		t.Error("no bash: want an error")
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCPUTempFromHwmon(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root+"/sys/class/hwmon/hwmon0/name", "nvme\n")
	writeFile(t, root+"/sys/class/hwmon/hwmon0/temp1_input", "40000\n")
	writeFile(t, root+"/sys/class/hwmon/hwmon3/name", "coretemp\n")
	writeFile(t, root+"/sys/class/hwmon/hwmon3/temp1_label", "Package id 0\n")
	writeFile(t, root+"/sys/class/hwmon/hwmon3/temp1_input", "54500\n")
	writeFile(t, root+"/sys/class/hwmon/hwmon3/temp2_label", "Core 0\n")
	writeFile(t, root+"/sys/class/hwmon/hwmon3/temp2_input", "51000\n")
	writeFile(t, root+"/sys/class/hwmon/hwmon3/temp3_label", "Core 1\n")
	writeFile(t, root+"/sys/class/hwmon/hwmon3/temp3_input", "53000\n")
	out, err := linuxCPUTemp(root)
	if err != nil || out != "CPU temperature: 54.5 °C (Package id 0, coretemp)\nCores: 51, 53 °C" {
		t.Fatalf("got %q, %v", out, err)
	}

	amd := t.TempDir()
	writeFile(t, amd+"/sys/class/hwmon/hwmon1/name", "k10temp\n")
	writeFile(t, amd+"/sys/class/hwmon/hwmon1/temp1_label", "Tctl\n")
	writeFile(t, amd+"/sys/class/hwmon/hwmon1/temp1_input", "61250\n")
	if out, err := linuxCPUTemp(amd); err != nil || !strings.HasPrefix(out, "CPU temperature: 61.2 °C (Tctl, k10temp)") {
		t.Fatalf("amd: %q, %v", out, err)
	}

	if _, err := linuxCPUTemp(t.TempDir()); err == nil {
		t.Fatal("no sensors: want an error")
	}
}

func TestSystemSummary(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root+"/proc/uptime", "93784.12 1000.0\n")
	writeFile(t, root+"/proc/loadavg", "0.52 0.40 0.31 1/234 5678\n")
	writeFile(t, root+"/proc/meminfo", "MemTotal:       16384000 kB\nMemFree: 1 kB\nMemAvailable:    8192000 kB\n")
	out, err := linuxSystemSummary(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Uptime: 1 d 2 h 3 min", "Load: 0.52 0.40 0.31", "Memory: 7.8 of 15.6 GiB used (50%)", "Disk /:"} {
		if !strings.Contains(out, want) {
			t.Errorf("summary lacks %q:\n%s", want, out)
		}
	}
}

func TestInfoRunsInProcess(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root+"/sys/class/thermal/thermal_zone0/type", "x86_pkg_temp\n")
	writeFile(t, root+"/sys/class/thermal/thermal_zone0/temp", "47000\n")
	e := &Executor{SysRoot: root}
	p := mustPlan(t, e, action.Definition{Name: "t", Kind: action.KindInfo, Mode: action.InfoCPUTemp, TimeoutSeconds: 5}, nil)
	res := e.Execute(context.Background(), p)
	if !res.OK || res.Output != "CPU temperature: 47.0 °C (x86_pkg_temp)" {
		t.Fatalf("result %+v", res)
	}
}

func TestScreenshotToolChoice(t *testing.T) {
	cases := []struct {
		tools []string
		env   map[string]string
		want  string // the tool, or part of the error
	}{
		{[]string{"grim", "scrot"}, map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, "grim"},
		{[]string{"scrot", "import"}, map[string]string{"DISPLAY": ":0"}, "scrot"},
		{[]string{"import"}, map[string]string{"DISPLAY": ":0"}, "import"},
		{[]string{"grim"}, map[string]string{"DISPLAY": ":0"}, "no screenshot tool"},
		{[]string{"scrot"}, map[string]string{}, "no graphical session"},
	}
	for _, c := range cases {
		e := planner(c.tools, c.env)
		p, err := e.Plan(action.Definition{Name: "Shot", Kind: action.KindInfo, Mode: action.InfoScreenshot, TimeoutSeconds: 20}, nil)
		if err != nil {
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("%v %v: error %v, want %q", c.tools, c.env, err, c.want)
			}
			continue
		}
		if p.Shot == nil {
			t.Errorf("%v %v: no Shot plan", c.tools, c.env)
		}
		if c.want == "no screenshot tool" || c.want == "no graphical session" {
			t.Errorf("%v %v: planned, want error %q", c.tools, c.env, c.want)
		}
	}
}
