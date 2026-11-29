//go:build linux

package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ivankaizer/doofer/internal/action"
)

// detach starts a program in its own session, unattached to the agent.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// killTree puts the command in its own process group and makes a timeout
// kill the whole group, not just the shell.
func killTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

func formatUptime(d time.Duration) string {
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	mins := int(d.Minutes()) % 60
	if days > 0 {
		return fmt.Sprintf("%d d %d h %d min", days, hours, mins)
	}
	return fmt.Sprintf("%d h %d min", hours, mins)
}

func (e *Executor) platformPlan(def action.Definition, values map[string]string) (plan, error) {
	switch def.Kind {
	case action.KindOpen:
		args := action.ExpandArgs(def.Args, values)
		if strings.Contains(def.Target, "://") || isDataFile(def.Target) {
			if len(args) > 0 {
				return plan{}, fmt.Errorf("a URL or file is opened without arguments")
			}
			_, opener, err := e.firstTool("xdg-open")
			if err != nil {
				return plan{}, fmt.Errorf("xdg-open is not installed, so URLs and files can't be opened")
			}
			return plan{Argv: []string{opener, def.Target}, Detach: true}, nil
		}
		path, err := e.lookPath(def.Target)
		if err != nil {
			return plan{}, fmt.Errorf("%s was not found on this PC", def.Target)
		}
		return plan{Argv: append([]string{path}, args...), Detach: true}, nil

	case action.KindVolume:
		tool, path, err := e.firstTool("wpctl", "pactl", "amixer")
		if err != nil {
			return plan{}, fmt.Errorf("no volume control found (%v)", err)
		}
		if def.Mode == action.VolumeToggleMute {
			switch tool {
			case "wpctl":
				return plan{Argv: []string{path, "set-mute", "@DEFAULT_AUDIO_SINK@", "toggle"},
					Then: []string{path, "get-volume", "@DEFAULT_AUDIO_SINK@"}}, nil
			case "pactl":
				return plan{Argv: []string{path, "set-sink-mute", "@DEFAULT_SINK@", "toggle"},
					Then: []string{path, "get-sink-mute", "@DEFAULT_SINK@"}}, nil
			default:
				return plan{Argv: []string{path, "sset", "Master", "toggle"}}, nil
			}
		}
		level, err := def.LevelValue(values)
		if err != nil {
			return plan{}, err
		}
		pct := strconv.Itoa(level) + "%"
		switch tool {
		case "wpctl":
			return plan{Argv: []string{path, "set-volume", "@DEFAULT_AUDIO_SINK@", pct},
				Then: []string{path, "get-volume", "@DEFAULT_AUDIO_SINK@"}}, nil
		case "pactl":
			return plan{Argv: []string{path, "set-sink-volume", "@DEFAULT_SINK@", pct},
				Then: []string{path, "get-sink-volume", "@DEFAULT_SINK@"}}, nil
		default:
			return plan{Argv: []string{path, "sset", "Master", pct}}, nil
		}

	case action.KindPower:
		_, path, err := e.firstTool("systemctl")
		if err != nil {
			return plan{}, fmt.Errorf("systemctl not found")
		}
		verb := map[string]string{
			action.PowerShutdown: "poweroff",
			action.PowerReboot:   "reboot",
			action.PowerSleep:    "suspend",
		}[def.Mode]
		return plan{Argv: []string{path, verb}, ReportFirst: true}, nil

	case action.KindInfo:
		if def.IsScreenshot() {
			return e.linuxScreenshot(def.Mode == action.InfoScreenshotMain)
		}
		root := e.SysRoot
		if root == "" {
			root = "/"
		}
		if def.Mode == action.InfoCPUTemp {
			return plan{Func: func(context.Context) (string, error) { return linuxCPUTemp(root) }}, nil
		}
		return plan{Func: func(context.Context) (string, error) { return linuxSystemSummary(root) }}, nil

	case action.KindScript:
		return e.scriptArgv(def, values)

	case action.KindKeys:
		return e.linuxKeys(def.Keys)
	}
	return plan{}, fmt.Errorf("%s actions are not supported on Linux", def.Kind)
}

// scriptArgv builds the interpreter command line for a script: the script
// path, then each argument as its own argv entry. Windows PowerShell does
// not exist here, so both PowerShell shells run pwsh.
func (e *Executor) scriptArgv(def action.Definition, values map[string]string) (plan, error) {
	args := action.ExpandArgs(def.Args, values)
	switch def.Shell {
	case "bash", "sh":
		_, path, err := e.firstTool(def.Shell)
		if err != nil {
			return plan{}, fmt.Errorf("%s is not installed on this PC", def.Shell)
		}
		return plan{Argv: append([]string{path, scriptPlaceholder}, args...), Script: def.Script, ScriptExt: ".sh"}, nil
	case "powershell", "pwsh":
		_, path, err := e.firstTool("pwsh")
		if err != nil {
			return plan{}, fmt.Errorf("PowerShell (pwsh) is not installed on this PC")
		}
		argv := []string{path, "-NoProfile", "-NonInteractive", "-File", scriptPlaceholder}
		return plan{Argv: append(argv, args...), Script: def.Script, ScriptExt: ".ps1"}, nil
	}
	return plan{}, fmt.Errorf("unknown shell %q", def.Shell)
}

func (e *Executor) getenv(key string) string {
	if e.Getenv != nil {
		return e.Getenv(key)
	}
	return os.Getenv(key)
}

// isDataFile reports whether target is an existing file that is not a
// program (so it should be opened with its default app).
func isDataFile(target string) bool {
	if !strings.Contains(target, "/") {
		return false
	}
	st, err := os.Stat(target)
	return err == nil && (st.IsDir() || st.Mode()&0o111 == 0)
}

var wtypeModifiers = map[string]string{"ctrl": "ctrl", "alt": "alt", "shift": "shift", "super": "logo"}

func (e *Executor) linuxKeys(combo string) (plan, error) {
	keys := action.SplitKeys(combo)
	names := strings.Split(combo, "+")
	if e.getenv("WAYLAND_DISPLAY") != "" {
		if path, err := e.lookPath("wtype"); err == nil {
			var argv []string
			var mods []string
			for i, k := range keys {
				if k.Modifier {
					mods = append(mods, wtypeModifiers[names[i]])
					argv = append(argv, "-M", wtypeModifiers[names[i]])
				} else {
					argv = append(argv, "-k", k.X11)
				}
			}
			for i := len(mods) - 1; i >= 0; i-- {
				argv = append(argv, "-m", mods[i])
			}
			return plan{Argv: append([]string{path}, argv...)}, nil
		}
	}
	if e.getenv("DISPLAY") == "" {
		return plan{}, fmt.Errorf("no graphical session to press keys in (DISPLAY is not set)")
	}
	path, err := e.lookPath("xdotool")
	if err != nil {
		return plan{}, fmt.Errorf("xdotool is not installed, so keys can't be pressed")
	}
	syms := make([]string, len(keys))
	for i, k := range keys {
		syms[i] = k.X11
	}
	return plan{Argv: []string{path, "key", "--clearmodifiers", strings.Join(syms, "+")}}, nil
}

func readTrim(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func milliC(s string) (float64, bool) {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return float64(n) / 1000, true
}

// linuxCPUTemp reads hwmon sensors: the package temperature from coretemp
// (Intel) or Tctl/Tdie from k10temp (AMD), plus per-core readings.
func linuxCPUTemp(root string) (string, error) {
	hwmons, _ := filepath.Glob(filepath.Join(root, "sys/class/hwmon/hwmon*"))
	for _, want := range []string{"coretemp", "k10temp", "zenpower", "cpu_thermal"} {
		for _, dir := range hwmons {
			if readTrim(filepath.Join(dir, "name")) != want {
				continue
			}
			inputs, _ := filepath.Glob(filepath.Join(dir, "temp*_input"))
			sort.Slice(inputs, func(i, j int) bool { return tempIndex(inputs[i]) < tempIndex(inputs[j]) })
			var main string
			var cores []string
			for _, in := range inputs {
				c, ok := milliC(readTrim(in))
				if !ok {
					continue
				}
				label := readTrim(strings.TrimSuffix(in, "_input") + "_label")
				switch {
				case strings.HasPrefix(label, "Package") || label == "Tctl" || label == "Tdie":
					if main == "" {
						main = fmt.Sprintf("CPU temperature: %.1f °C (%s, %s)", c, label, want)
					}
				case strings.HasPrefix(label, "Core"):
					cores = append(cores, fmt.Sprintf("%.0f", c))
				case main == "" && label == "":
					main = fmt.Sprintf("CPU temperature: %.1f °C (%s)", c, want)
				}
			}
			if main == "" && len(cores) > 0 {
				main = "CPU temperature (hottest core): " + hottest(cores) + " °C"
			}
			if main != "" {
				if len(cores) > 0 {
					main += "\nCores: " + strings.Join(cores, ", ") + " °C"
				}
				return main, nil
			}
		}
	}
	zones, _ := filepath.Glob(filepath.Join(root, "sys/class/thermal/thermal_zone*"))
	for _, z := range zones {
		if t := readTrim(filepath.Join(z, "type")); t == "x86_pkg_temp" || strings.Contains(t, "cpu") {
			if c, ok := milliC(readTrim(filepath.Join(z, "temp"))); ok {
				return fmt.Sprintf("CPU temperature: %.1f °C (%s)", c, t), nil
			}
		}
	}
	return "", fmt.Errorf("no CPU temperature sensor found")
}

func tempIndex(path string) int {
	base := filepath.Base(path) // temp12_input
	n, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(base, "temp"), "_input"))
	return n
}

func hottest(values []string) string {
	best := values[0]
	bv, _ := strconv.ParseFloat(best, 64)
	for _, v := range values[1:] {
		if f, _ := strconv.ParseFloat(v, 64); f > bv {
			best, bv = v, f
		}
	}
	return best
}

// linuxSystemSummary reports host, uptime, load, memory and disk.
func linuxSystemSummary(root string) (string, error) {
	var b strings.Builder
	host, _ := os.Hostname()
	fmt.Fprintf(&b, "Host: %s\n", host)
	if f := strings.Fields(readTrim(filepath.Join(root, "proc/uptime"))); len(f) > 0 {
		if secs, err := strconv.ParseFloat(f[0], 64); err == nil {
			fmt.Fprintf(&b, "Uptime: %s\n", formatUptime(time.Duration(secs)*time.Second))
		}
	}
	if f := strings.Fields(readTrim(filepath.Join(root, "proc/loadavg"))); len(f) >= 3 {
		fmt.Fprintf(&b, "Load: %s %s %s\n", f[0], f[1], f[2])
	}
	mem := map[string]float64{}
	for _, line := range strings.Split(readTrim(filepath.Join(root, "proc/meminfo")), "\n") {
		if f := strings.Fields(line); len(f) >= 2 {
			if v, err := strconv.ParseFloat(f[1], 64); err == nil {
				mem[strings.TrimSuffix(f[0], ":")] = v // kB
			}
		}
	}
	if total := mem["MemTotal"]; total > 0 {
		used := total - mem["MemAvailable"]
		fmt.Fprintf(&b, "Memory: %.1f of %.1f GiB used (%.0f%%)\n", used/1048576, total/1048576, used/total*100)
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(filepath.Join(root, "."), &st); err == nil && st.Blocks > 0 {
		total := float64(st.Blocks) * float64(st.Bsize)
		free := float64(st.Bavail) * float64(st.Bsize)
		fmt.Fprintf(&b, "Disk /: %.0f of %.0f GiB free\n", free/(1<<30), total/(1<<30))
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}
