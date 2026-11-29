//go:build windows

package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// platformDiagnostics adds what matters for actions that work on the
// screen: the agent's rights, whether the screen is reachable, and the app
// in front.
func platformDiagnostics() []string {
	out := []string{"Runs as: " + rightsText()}
	var session uint32
	if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) == nil {
		out = append(out, fmt.Sprintf("Windows session: %d", session))
	}
	if screenVisible() {
		out = append(out, "Screen: unlocked; key presses and screenshots reach it")
	} else {
		out = append(out, "Screen: LOCKED, a UAC prompt or the sign-in screen; key presses and screenshots don't reach it")
	}
	if lvl := shellIntegrity(); lvl > 0 {
		line := "Desktop (Explorer): integrity " + integrityName(lvl)
		if lvl >= 0x3000 {
			line += "; UAC looks turned off, so every app runs as administrator"
		}
		out = append(out, line)
	}
	return append(out, "Active app: "+activeWindow())
}

var procGetShellWindow = user32.NewProc("GetShellWindow")

// shellIntegrity is the integrity level of the desktop shell (Explorer),
// or 0 if it can't be read.
func shellIntegrity() uint32 {
	hwnd, _, _ := procGetShellWindow.Call()
	if hwnd == 0 {
		return 0
	}
	var pid uint32
	windows.GetWindowThreadProcessId(windows.HWND(hwnd), &pid)
	return processIntegrity(pid)
}

// processIntegrity is the integrity level of a process, or 0 if it can't
// be read.
func processIntegrity(pid uint32) uint32 {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var tok windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok); err != nil {
		return 0
	}
	defer tok.Close()
	lvl, err := integrityOf(tok)
	if err != nil {
		return 0
	}
	return lvl
}

// integrityOf returns the mandatory integrity level of a token (its RID:
// 0x2000 medium, 0x3000 high, ...).
func integrityOf(tok windows.Token) (uint32, error) {
	var n uint32
	windows.GetTokenInformation(tok, windows.TokenIntegrityLevel, nil, 0, &n)
	if n == 0 {
		return 0, fmt.Errorf("token integrity: empty")
	}
	buf := make([]byte, n)
	if err := windows.GetTokenInformation(tok, windows.TokenIntegrityLevel, &buf[0], n, &n); err != nil {
		return 0, err
	}
	sid := (*windows.Tokenmandatorylabel)(unsafe.Pointer(&buf[0])).Label.Sid
	return sid.SubAuthority(uint32(sid.SubAuthorityCount()) - 1), nil
}

func integrityName(rid uint32) string {
	switch {
	case rid >= 0x4000:
		return "system"
	case rid >= 0x3000:
		return "high (administrator)"
	case rid >= 0x2000:
		return "medium (normal)"
	case rid >= 0x1000:
		return "low"
	default:
		return "untrusted"
	}
}

func rightsText() string {
	s := "normal user"
	if (windowsPlatform{}).CheckUnprivileged() != nil {
		s = "ADMINISTRATOR"
	}
	if os.Getenv(relaunchedEnv) != "" {
		s += ", restarted without the administrator rights it was started with"
	}
	if lvl, err := integrityOf(windows.GetCurrentProcessToken()); err == nil {
		s += ", integrity " + integrityName(lvl)
	}
	return s
}

// activeWindow names the program of the foreground window and says whether
// Windows will let this agent's key presses reach it: input from a process
// is silently dropped for windows of a higher integrity level.
func activeWindow() string {
	hwnd := windows.GetForegroundWindow()
	if hwnd == 0 {
		return "none (the desktop, or the screen is locked)"
	}
	var pid uint32
	windows.GetWindowThreadProcessId(hwnd, &pid)
	name := fmt.Sprintf("process %d", pid)
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return name + " (can't look at it: " + err.Error() + ")"
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) == nil {
		name = filepath.Base(windows.UTF16ToString(buf[:n]))
	}
	var tok windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok); err != nil {
		return name + ", probably runs as administrator: Windows blocks key presses from Doofer to it"
	}
	defer tok.Close()
	theirs, err1 := integrityOf(tok)
	mine, err2 := integrityOf(windows.GetCurrentProcessToken())
	if err1 == nil && err2 == nil && theirs > mine {
		return fmt.Sprintf("%s, runs with higher rights (%s): Windows blocks key presses from Doofer to it", name, integrityName(theirs))
	}
	return name
}
