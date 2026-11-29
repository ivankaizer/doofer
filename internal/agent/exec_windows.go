//go:build windows

package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/ivankaizer/doofer/internal/action"
)

var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	procKeybdEvent   = user32.NewProc("keybd_event")
	kernel32         = windows.NewLazySystemDLL("kernel32.dll")
	procTickCount64  = kernel32.NewProc("GetTickCount64")
	procMemoryStatus = kernel32.NewProc("GlobalMemoryStatusEx")
	powrprof         = windows.NewLazySystemDLL("powrprof.dll")
	procSuspend      = powrprof.NewProc("SetSuspendState")
)

const (
	keyeventfExtended = 0x1
	keyeventfKeyUp    = 0x2
	vkVolumeMute      = 0xAD
	vkVolumeDown      = 0xAE
	vkVolumeUp        = 0xAF
)

// cpuTempScript is fixed program text, not user input. The WMI class often
// needs administrator rights; the error then says so.
const cpuTempScript = `$ErrorActionPreference = 'Stop'
try {
  Get-CimInstance -Namespace root/wmi -ClassName MSAcpi_ThermalZoneTemperature |
    ForEach-Object { 'CPU temperature: {0:N1} °C ({1})' -f ($_.CurrentTemperature / 10 - 273.15), $_.InstanceName }
} catch {
  Write-Output "Windows does not expose the CPU temperature to normal users on this PC ($($_.Exception.Message))."
  exit 1
}`

func (e *Executor) platformPlan(def action.Definition, values map[string]string) (plan, error) {
	switch def.Kind {
	case action.KindOpen:
		args := action.ExpandArgs(def.Args, values)
		target, err := def.TargetValue(values)
		if err != nil {
			return plan{}, err
		}
		return plan{Func: func(context.Context) (string, error) {
			return "Opened " + target, shellOpen(target, args)
		}}, nil

	case action.KindVolume:
		if def.Mode == action.VolumeToggleMute {
			return plan{Func: func(context.Context) (string, error) {
				pressVK(vkVolumeMute, true)
				return "Toggled mute", nil
			}}, nil
		}
		level, err := def.LevelValue(values)
		if err != nil {
			return plan{}, err
		}
		return plan{Func: func(context.Context) (string, error) {
			// Each volume key step is 2%: go to 0, then up to the level.
			for i := 0; i < 50; i++ {
				pressVK(vkVolumeDown, true)
			}
			for i := 0; i < (level+1)/2; i++ {
				pressVK(vkVolumeUp, true)
			}
			return fmt.Sprintf("Volume set to %d%%", level), nil
		}}, nil

	case action.KindPower:
		switch def.Mode {
		case action.PowerShutdown:
			return plan{Argv: []string{systemExe("shutdown.exe"), "/s", "/t", "0"}, ReportFirst: true}, nil
		case action.PowerReboot:
			return plan{Argv: []string{systemExe("shutdown.exe"), "/r", "/t", "0"}, ReportFirst: true}, nil
		default:
			return plan{ReportFirst: true, Func: func(context.Context) (string, error) {
				// SetSuspendState(hibernate=FALSE, force=FALSE, wakeupEventsDisabled=FALSE)
				r, _, err := procSuspend.Call(0, 0, 0)
				if r == 0 {
					return "", fmt.Errorf("sleep failed: %v", err)
				}
				return "Going to sleep", nil
			}}, nil
		}

	case action.KindInfo:
		if def.IsScreenshot() {
			return screenshotPlan(def.Mode == action.InfoScreenshotMain), nil
		}
		if def.Mode == action.InfoCPUTemp {
			_, ps, err := e.firstTool("powershell")
			if err != nil {
				return plan{}, err
			}
			return plan{Argv: []string{ps, "-NoProfile", "-NonInteractive", "-Command", cpuTempScript}}, nil
		}
		return plan{Func: func(context.Context) (string, error) { return windowsSystemSummary(), nil }}, nil

	case action.KindScript:
		return e.scriptArgv(def, values)

	case action.KindKeys:
		keys := action.SplitKeys(def.Keys)
		return plan{Func: func(context.Context) (string, error) {
			pressCombo(keys)
			return "Pressed " + def.Keys, nil
		}}, nil
	}
	return plan{}, fmt.Errorf("%s actions are not supported on Windows", def.Kind)
}

func systemExe(name string) string {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return name
	}
	return dir + `\` + name
}

// shellOpen opens a program, file or URL the way Explorer would.
func shellOpen(target string, args []string) error {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = syscall.EscapeArg(a)
	}
	verb, _ := windows.UTF16PtrFromString("open")
	file, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	var params *uint16
	if len(quoted) > 0 {
		params, err = windows.UTF16PtrFromString(strings.Join(quoted, " "))
		if err != nil {
			return err
		}
	}
	if err := windows.ShellExecute(0, verb, file, params, nil, windows.SW_SHOWNORMAL); err != nil {
		return fmt.Errorf("could not open %s: %w", target, err)
	}
	return nil
}

func keyEvent(vk uint16, extended, up bool) {
	var flags uintptr
	if extended {
		flags |= keyeventfExtended
	}
	if up {
		flags |= keyeventfKeyUp
	}
	procKeybdEvent.Call(uintptr(vk), 0, flags, 0)
}

func pressVK(vk uint16, extended bool) {
	keyEvent(vk, extended, false)
	keyEvent(vk, extended, true)
	time.Sleep(5 * time.Millisecond)
}

// pressCombo holds the modifiers, taps the key, and releases in reverse.
func pressCombo(keys []action.Key) {
	for _, k := range keys {
		keyEvent(k.VK, k.Extended, false)
		time.Sleep(15 * time.Millisecond)
	}
	for i := len(keys) - 1; i >= 0; i-- {
		keyEvent(keys[i].VK, keys[i].Extended, true)
		time.Sleep(15 * time.Millisecond)
	}
}

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

func windowsSystemSummary() string {
	var b strings.Builder
	host, _ := os.Hostname()
	fmt.Fprintf(&b, "Host: %s\n", host)
	if ms, _, _ := procTickCount64.Call(); ms != 0 {
		d := time.Duration(ms) * time.Millisecond
		fmt.Fprintf(&b, "Uptime: %d d %d h %d min\n", int(d.Hours())/24, int(d.Hours())%24, int(d.Minutes())%60)
	}
	m := memoryStatusEx{Length: uint32(unsafe.Sizeof(memoryStatusEx{}))}
	if r, _, _ := procMemoryStatus.Call(uintptr(unsafe.Pointer(&m))); r != 0 && m.TotalPhys > 0 {
		used := m.TotalPhys - m.AvailPhys
		fmt.Fprintf(&b, "Memory: %.1f of %.1f GiB used (%d%%)\n",
			float64(used)/(1<<30), float64(m.TotalPhys)/(1<<30), m.MemoryLoad)
	}
	drive := os.Getenv("SystemDrive") + `\`
	if p, err := windows.UTF16PtrFromString(drive); err == nil {
		var free, total, totalFree uint64
		if windows.GetDiskFreeSpaceEx(p, &free, &total, &totalFree) == nil && total > 0 {
			fmt.Fprintf(&b, "Disk %s: %.0f of %.0f GiB free\n", drive, float64(free)/(1<<30), float64(total)/(1<<30))
		}
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// detach: GUI programs are opened with ShellExecute; this is for programs
// started directly.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
}

// killTree hides console windows (the agent has none, so a console child
// would open one) and kills the whole tree on timeout.
func killTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, HideWindow: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		kill := exec.Command(systemExe("taskkill.exe"), "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
		kill.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, HideWindow: true}
		if err := kill.Run(); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}

// scriptArgv builds the interpreter command line for a script: the script
// path, then each argument as its own argv entry.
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
		names := []string{"pwsh"}
		if def.Shell == "powershell" {
			names = []string{"powershell"}
		}
		_, path, err := e.firstTool(names...)
		if err != nil {
			return plan{}, fmt.Errorf("PowerShell (%s) is not installed on this PC", strings.Join(names, " or "))
		}
		argv := []string{path, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPlaceholder}
		return plan{Argv: append(argv, args...), Script: def.Script, ScriptExt: ".ps1"}, nil
	}
	return plan{}, fmt.Errorf("unknown shell %q", def.Shell)
}
