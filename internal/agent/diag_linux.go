//go:build linux

package agent

import "os"

// platformDiagnostics says what the actions that need a desktop depend on.
func platformDiagnostics() []string {
	session := os.Getenv("XDG_SESSION_TYPE")
	if session == "" {
		session = "unknown"
	}
	display := "none"
	switch {
	case os.Getenv("WAYLAND_DISPLAY") != "":
		display = "Wayland " + os.Getenv("WAYLAND_DISPLAY")
	case os.Getenv("DISPLAY") != "":
		display = "X11 " + os.Getenv("DISPLAY")
	}
	rights := "normal user"
	if os.Geteuid() == 0 {
		rights = "root (the agent refuses to run so)"
	}
	return []string{"Rights: " + rights, "Session: " + session + ", display: " + display}
}
