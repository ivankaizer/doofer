package action

import "slices"

// Preset is a ready-made action offered on the home page. Adding one stores
// an ordinary action; the PC still has to approve it like any other.
type Preset struct {
	ID  string // stable, e.g. "keys.playpause"
	Def Definition
}

// PresetGroup is one tab of presets: every preset in it has this kind.
type PresetGroup struct {
	Kind    string
	Label   string
	Presets []Preset
}

func preset(id string, d Definition) Preset {
	if d.TimeoutSeconds == 0 {
		d.TimeoutSeconds = DefaultTimeout
	}
	return Preset{ID: id, Def: d}
}

// turnOffDisplay asks Windows to power the monitors down (SC_MONITORPOWER).
// PostMessage, not SendMessage: a broadcast SendMessage can hang on a window
// that does not answer.
const turnOffDisplay = `Add-Type -Namespace Doofer -Name Display -MemberDefinition '[DllImport("user32.dll")] public static extern bool PostMessage(int hWnd, int msg, int wParam, int lParam);'
[Doofer.Display]::PostMessage(0xFFFF, 0x0112, 0xF170, 2) | Out-Null
"Display off"
`

const emptyRecycleBin = `Clear-RecycleBin -Force -ErrorAction SilentlyContinue
"Recycle Bin emptied"
`

// OpenLinkPreset opens a link sent from the phone ("Share → Doofer"). The PC
// approves it once; each link is then checked to be a plain http(s) address
// on the server and again on the PC.
var OpenLinkPreset = preset("open.link", Definition{Name: "Open link", Kind: KindOpen, Target: "{url}",
	Params: []Param{{Name: "url", Type: ParamURL}}})

// PresetGroups lists the presets by tab, in the order the home page shows
// them: what is used from the couch first.
var PresetGroups = []PresetGroup{
	{KindKeys, "Keys", []Preset{
		preset("keys.playpause", Definition{Name: "Play / Pause", Kind: KindKeys, Keys: "playpause"}),
		preset("keys.nexttrack", Definition{Name: "Next track", Kind: KindKeys, Keys: "nexttrack"}),
		preset("keys.fullscreen", Definition{Name: "Fullscreen", Kind: KindKeys, Keys: "f11"}),
		preset("keys.switchwindow", Definition{Name: "Switch window", Kind: KindKeys, Keys: "alt+tab"}),
		preset("keys.desktop", Definition{Name: "Show desktop", Kind: KindKeys, Keys: "super+d"}),
	}},
	{KindVolume, "Volume", []Preset{
		preset("volume.mute", Definition{Name: "Mute", Kind: KindVolume, Mode: VolumeToggleMute}),
		preset("volume.set", Definition{Name: "Volume", Kind: KindVolume, Mode: VolumeSet, Level: "{level}",
			Params: []Param{{Name: "level", Type: ParamInt, Min: 0, Max: 100}}}),
		preset("volume.quiet", Definition{Name: "Quiet", Kind: KindVolume, Mode: VolumeSet, Level: "20"}),
	}},
	{KindOpen, "Open", []Preset{
		OpenLinkPreset,
		preset("open.youtube", Definition{Name: "YouTube", Kind: KindOpen, Target: "https://www.youtube.com"}),
		preset("open.bigpicture", Definition{Name: "Steam Big Picture", Kind: KindOpen, Target: "steam://open/bigpicture"}),
		preset("open.spotify", Definition{Name: "Spotify", Kind: KindOpen, Target: "spotify:"}),
		preset("open.lock", Definition{Name: "Lock screen", Kind: KindOpen, Target: "rundll32.exe",
			Args: []string{"user32.dll,LockWorkStation"}}),
	}},
	{KindScript, "Script", []Preset{
		preset("script.displayoff", Definition{Name: "Turn off display", Kind: KindScript, Shell: "powershell", Script: turnOffDisplay}),
		preset("script.recyclebin", Definition{Name: "Empty Recycle Bin", Kind: KindScript, Shell: "powershell", Script: emptyRecycleBin}),
	}},
	{KindInfo, "Info", []Preset{
		preset("info.cputemp", Definition{Name: "CPU temperature", Kind: KindInfo, Mode: InfoCPUTemp}),
		preset("info.system", Definition{Name: "System info", Kind: KindInfo, Mode: InfoSystem}),
		preset("info.diagnostics", Definition{Name: "Diagnostics", Kind: KindInfo, Mode: InfoDiagnostics}),
		preset("info.screenshot", Definition{Name: "Screenshot", Kind: KindInfo, Mode: InfoScreenshot}),
	}},
	{KindPower, "Power", []Preset{
		preset("power.sleep", Definition{Name: "Sleep", Kind: KindPower, Mode: PowerSleep}),
		preset("power.reboot", Definition{Name: "Restart", Kind: KindPower, Mode: PowerReboot}),
		preset("power.shutdown", Definition{Name: "Shut down", Kind: KindPower, Mode: PowerShutdown}),
	}},
}

// PresetByID finds a preset.
func PresetByID(id string) (Preset, bool) {
	for _, g := range PresetGroups {
		for _, p := range g.Presets {
			if p.ID == id {
				return p, true
			}
		}
	}
	return Preset{}, false
}

// SameBehavior reports whether two definitions do the same thing, ignoring
// identity, name and time limit: a renamed copy of a preset still counts as
// that preset being added.
func SameBehavior(a, b Definition) bool {
	return a.Kind == b.Kind && a.Mode == b.Mode && a.Target == b.Target &&
		a.Shell == b.Shell && a.Script == b.Script && a.Keys == b.Keys &&
		a.Level == b.Level && slices.Equal(a.Args, b.Args) &&
		slices.EqualFunc(a.Params, b.Params, func(x, y Param) bool {
			return x.Name == y.Name && x.Type == y.Type && x.Min == y.Min && x.Max == y.Max &&
				slices.Equal(x.Options, y.Options)
		})
}
