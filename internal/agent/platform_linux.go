//go:build linux

package agent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// linuxPlatform runs the agent in a Linux desktop session: it starts with
// the graphical session (XDG autostart), where it can press keys and open
// apps, and talks to the person at the PC on the terminal.
type linuxPlatform struct{}

// NewPlatform returns the platform for this OS.
func NewPlatform() Platform { return linuxPlatform{} }

func (linuxPlatform) Name() string { return "linux" }

func (linuxPlatform) Hostname() string {
	h, _ := os.Hostname()
	return h
}

func xdgDir(env, fallback string) (string, error) {
	if d := os.Getenv(env); filepath.IsAbs(d) {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, fallback), nil
}

// DataDir is $XDG_STATE_HOME/doofer (~/.local/state/doofer).
func (linuxPlatform) DataDir() (string, error) {
	d, err := xdgDir("XDG_STATE_HOME", ".local/state")
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "doofer"), nil
}

func (linuxPlatform) InstallPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "bin", "doofer-agent"), nil
}

// Protect: Linux has no DPAPI. The secret's protection is the file mode
// (0600 in a 0700 directory), as for an SSH key.
func (linuxPlatform) Protect(b []byte) ([]byte, error)   { return append([]byte(nil), b...), nil }
func (linuxPlatform) Unprotect(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }

func (linuxPlatform) CheckUnprivileged() error {
	if os.Geteuid() == 0 {
		return ErrElevated
	}
	return nil
}

// RelaunchUnprivileged: root can't become the desktop user by itself.
func (linuxPlatform) RelaunchUnprivileged() error { return ErrUnsupported }

func lockPath() (string, error) {
	dir, err := (linuxPlatform{}).DataDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.Join(dir, "agent.lock"), nil
}

// SingleInstance holds an exclusive flock and records the PID in the file.
func (linuxPlatform) SingleInstance() (func(), error) {
	path, err := lockPath()
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrAlreadyRunning
		}
		return nil, fmt.Errorf("instance lock: %w", err)
	}
	f.Truncate(0)
	f.WriteAt([]byte(strconv.Itoa(os.Getpid())), 0)
	return func() {
		f.Truncate(0)
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// StopSignal fires on SIGTERM (sent by StopRunning, systemd or logout).
func (linuxPlatform) StopSignal() (<-chan struct{}, func(), error) {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM)
	stop := make(chan struct{})
	quit := make(chan struct{})
	go func() {
		select {
		case <-sigs:
			close(stop)
		case <-quit:
		}
	}()
	return stop, func() { signal.Stop(sigs); close(quit) }, nil
}

func lockHeld(path string) bool {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return true
	}
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

// StopRunning sends SIGTERM to the agent holding the lock and waits for the
// lock to be released.
func (linuxPlatform) StopRunning(timeout time.Duration) error {
	path, err := lockPath()
	if err != nil {
		return err
	}
	if !lockHeld(path) {
		return nil
	}
	b, _ := os.ReadFile(path)
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		return errors.New("an agent is running but its process id is unknown; stop it and try again")
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("stop running agent: %w", err)
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !lockHeld(path) {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("the running agent (pid %d) did not stop", pid)
}

// RegisterApp: there is no system list of per-user apps to join; the agent
// is a binary in ~/.local/bin and an autostart entry.
func (linuxPlatform) RegisterApp(exe, version string) error { return nil }

// UnregisterApp removes the installed binary.
func (p linuxPlatform) UnregisterApp() error {
	path, err := p.InstallPath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func autostartPath() (string, error) {
	d, err := xdgDir("XDG_CONFIG_HOME", ".config")
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "autostart", "doofer-agent.desktop"), nil
}

// desktopQuote quotes an Exec argument per the Desktop Entry spec.
func desktopQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\\\`, `"`, `\"`, "`", "\\`", `$`, `\$`)
	return `"` + r.Replace(s) + `"`
}

// EnableAutostart writes an XDG autostart entry, so the agent starts with
// the graphical session (where it can press keys and open apps).
func (linuxPlatform) EnableAutostart(exe string, args []string) error {
	path, err := autostartPath()
	if err != nil {
		return err
	}
	parts := []string{desktopQuote(exe)}
	for _, a := range args {
		parts = append(parts, desktopQuote(a))
	}
	entry := "[Desktop Entry]\nType=Application\nName=Doofer agent\n" +
		"Exec=" + strings.Join(parts, " ") + "\nNoDisplay=true\nX-GNOME-Autostart-enabled=true\n"
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(entry), 0o644)
}

func (linuxPlatform) DisableAutostart() error {
	path, err := autostartPath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// StartDetached starts exe in a new session, detached from this process.
func (linuxPlatform) StartDetached(exe string, args []string) error {
	cmd := exec.Command(exe, args...)
	cmd.Dir = homeDir()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func (linuxPlatform) Notify(title, message string, isError bool) {
	w := os.Stdout
	if isError {
		w = os.Stderr
	}
	fmt.Fprintln(w, message)
}

// Confirm prints the text and asks on the terminal; only "yes" approves.
func (linuxPlatform) Confirm(title, message string) bool {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Approving needs a terminal: run this command in one.")
		return false
	}
	defer tty.Close()
	fmt.Fprintf(tty, "\n=== %s ===\n%s\nType yes to approve, anything else to skip: ", title, message)
	line, _ := bufio.NewReader(tty).ReadString('\n')
	return strings.TrimSpace(strings.ToLower(line)) == "yes"
}

// RunTray: the Linux agent has no tray icon (desktops differ too much);
// `doofer-agent approve` in a terminal does what the tray's menu does.
func (linuxPlatform) RunTray(ctx context.Context, _ Tray) { <-ctx.Done() }
