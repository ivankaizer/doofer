//go:build windows

package agent

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The agent installs itself: pair copies it to InstallPath, and these list
// it in Settings → Apps (per user, under HKCU, so no administrator rights)
// and in the Start menu.

const uninstallKeyPath = `Software\Microsoft\Windows\CurrentVersion\Uninstall\Doofer`

//go:embed icons/doofer.ico
var appIcon []byte

func startMenuShortcut() (string, error) {
	dir, err := windows.KnownFolderPath(windows.FOLDERID_Programs, 0)
	if err != nil {
		return "", fmt.Errorf("find the Start menu: %w", err)
	}
	return filepath.Join(dir, "Doofer.lnk"), nil
}

func (windowsPlatform) RegisterApp(exe, version string) error {
	dir := filepath.Dir(exe)
	icon := filepath.Join(dir, "doofer.ico")
	if old, err := os.ReadFile(icon); err != nil || !bytes.Equal(old, appIcon) {
		if err := os.WriteFile(icon, appIcon, 0o600); err != nil {
			return fmt.Errorf("write the icon: %w", err)
		}
	}

	k, _, err := registry.CreateKey(registry.CURRENT_USER, uninstallKeyPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("list in Apps: %w", err)
	}
	defer k.Close()
	uninstall := syscall.EscapeArg(exe) + " uninstall"
	var size uint32
	if fi, err := os.Stat(exe); err == nil {
		size = uint32(fi.Size() / 1024)
	}
	for name, v := range map[string]string{
		"DisplayName":          "Doofer",
		"DisplayVersion":       version,
		"Publisher":            "Doofer",
		"DisplayIcon":          icon,
		"InstallLocation":      dir,
		"UninstallString":      uninstall,
		"QuietUninstallString": uninstall,
	} {
		if err := k.SetStringValue(name, v); err != nil {
			return fmt.Errorf("list in Apps: %w", err)
		}
	}
	for name, v := range map[string]uint32{"NoModify": 1, "NoRepair": 1, "EstimatedSize": size} {
		if err := k.SetDWordValue(name, v); err != nil {
			return fmt.Errorf("list in Apps: %w", err)
		}
	}

	lnk, err := startMenuShortcut()
	if err != nil {
		return err
	}
	if _, err := os.Stat(lnk); err == nil {
		return nil
	}
	// Shortcuts are COM objects; PowerShell makes one without cgo. The
	// paths go in through the environment, never into the script text.
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command",
		`$s = (New-Object -ComObject WScript.Shell).CreateShortcut($env:DOOFER_LNK); `+
			`$s.TargetPath = $env:DOOFER_EXE; $s.Arguments = 'run'; $s.IconLocation = $env:DOOFER_ICON; `+
			`$s.Description = 'Doofer: run actions on this PC from your phone'; $s.Save()`)
	cmd.Env = append(os.Environ(), "DOOFER_LNK="+lnk, "DOOFER_EXE="+exe, "DOOFER_ICON="+icon)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("add to the Start menu: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (windowsPlatform) UnregisterApp() error {
	var errs []error
	if err := registry.DeleteKey(registry.CURRENT_USER, uninstallKeyPath); err != nil && !errors.Is(err, registry.ErrNotExist) {
		errs = append(errs, fmt.Errorf("remove from Apps: %w", err))
	}
	if lnk, err := startMenuShortcut(); err == nil {
		if err := os.Remove(lnk); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, fmt.Errorf("remove from the Start menu: %w", err))
		}
	}

	// The install folder holds this very binary, which can't delete itself
	// while it runs: a hidden cmd removes the folder once this process has
	// exited. Only ever the install folder, never wherever we were run from.
	installed, err := (windowsPlatform{}).InstallPath()
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	dir := filepath.Dir(installed)
	if _, err := os.Stat(dir); err != nil {
		return errors.Join(errs...)
	}
	cmdExe := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	cmd := exec.Command(cmdExe)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		// ping is the classic wait in cmd; rmdir retries are unnecessary
		// since the agent stopped before this runs.
		CmdLine:       fmt.Sprintf(`/d /c ping -n 4 127.0.0.1 >nul & rmdir /s /q "%s"`, dir),
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	if err := cmd.Start(); err != nil {
		errs = append(errs, fmt.Errorf("remove %s: %w", dir, err))
	} else {
		cmd.Process.Release()
	}
	return errors.Join(errs...)
}
