package agent

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrElevated means the agent was started as administrator or SYSTEM.
	// It must run as the signed-in user only.
	ErrElevated = errors.New("running with administrator rights")
	// ErrAlreadyRunning means another agent holds the per-user instance lock.
	ErrAlreadyRunning = errors.New("agent already running")
	// ErrUnsupported means this OS (or this operation on it) has no agent
	// support: the agent runs on Windows and Linux.
	ErrUnsupported = errors.New("not supported here: the agent runs on Windows and Linux")
)

// Platform is everything OS-specific the agent needs. The Windows
// implementation is in platform_windows.go; tests use a fake.
type Platform interface {
	// Name is reported to the server when pairing, e.g. "windows".
	Name() string
	Hostname() string
	// DataDir holds the config and logs. It must be per user and must not
	// roam between machines: the credential identifies one PC.
	DataDir() (string, error)
	// InstallPath is where pair copies the agent binary for autostart.
	InstallPath() (string, error)

	// Protect encrypts the device credential so only the current OS user on
	// this machine can decrypt it; Unprotect reverses it.
	Protect(plain []byte) ([]byte, error)
	Unprotect(blob []byte) ([]byte, error)

	// CheckUnprivileged returns ErrElevated when running as administrator or
	// SYSTEM.
	CheckUnprivileged() error
	// RelaunchUnprivileged starts this program again, with the same
	// arguments, without administrator rights, and returns once it has
	// started. It fails if this process already is such a relaunch.
	RelaunchUnprivileged() error
	// SingleInstance takes the per-user agent lock, or returns
	// ErrAlreadyRunning.
	SingleInstance() (release func(), err error)
	// StopSignal returns a channel that is closed when another process asks
	// this agent to stop (re-pairing, unpairing).
	StopSignal() (stop <-chan struct{}, release func(), err error)
	// StopRunning asks a running agent to stop and waits for it to exit.
	StopRunning(timeout time.Duration) error

	// RegisterApp lists the installed agent in the system's app list (with
	// "uninstall" as its uninstaller) and its Start menu. UnregisterApp
	// removes those and, once this process exits, the install folder.
	RegisterApp(exe, version string) error
	UnregisterApp() error

	EnableAutostart(exe string, args []string) error
	DisableAutostart() error
	StartDetached(exe string, args []string) error

	// Notify tells the user something. The agent has no console window, so
	// on Windows this is a message box.
	Notify(title, message string, isError bool)
	// Confirm shows message and asks the person at the PC to approve it.
	// Anything but an explicit yes is a no.
	Confirm(title, message string) bool

	// RunTray shows the notification-area icon and its menu until ctx ends.
	// It must be called on the main goroutine.
	RunTray(ctx context.Context, t Tray)
}
