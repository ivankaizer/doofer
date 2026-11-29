package agent

import (
	"bytes"
	"github.com/ivankaizer/doofer/internal/agent/link"
	"github.com/ivankaizer/doofer/internal/agent/link/linktest"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakePlatform records what the agent asks of the OS.
type fakePlatform struct {
	mu          sync.Mutex
	dir         string
	elevated    bool
	running     bool
	autostart   []string
	started     [][]string
	stopCalls   int
	notes       []string
	errorNotes  int
	stop        chan struct{}
	protectFail bool
	answers     []bool   // Confirm answers, in order; missing = no
	prompts     []string // texts shown by Confirm
	tray        *Tray    // what run showed in the tray
	registered  string   // RegisterApp's exe; "" after UnregisterApp
	relaunch    error    // RelaunchUnprivileged's result; nil means ErrUnsupported
	relaunched  int      // RelaunchUnprivileged calls
}

func newFakePlatform(t *testing.T) *fakePlatform {
	return &fakePlatform{dir: t.TempDir(), stop: make(chan struct{})}
}

func (f *fakePlatform) Name() string             { return "windows" }
func (f *fakePlatform) Hostname() string         { return "DESKTOP-TEST" }
func (f *fakePlatform) DataDir() (string, error) { return filepath.Join(f.dir, "data"), nil }
func (f *fakePlatform) InstallPath() (string, error) {
	return filepath.Join(f.dir, "bin", "agent.exe"), nil
}

// Protect stands in for DPAPI: reversible, but never the plain bytes.
func (f *fakePlatform) Protect(b []byte) ([]byte, error) {
	if f.protectFail {
		return nil, errors.New("dpapi unavailable")
	}
	out := append([]byte("prot:"), b...)
	for i := 5; i < len(out); i++ {
		out[i] ^= 0x5a
	}
	return out, nil
}

func (f *fakePlatform) Unprotect(b []byte) ([]byte, error) {
	if !bytes.HasPrefix(b, []byte("prot:")) {
		return nil, errors.New("not protected by this user")
	}
	out := slices.Clone(b[5:])
	for i := range out {
		out[i] ^= 0x5a
	}
	return out, nil
}

func (f *fakePlatform) CheckUnprivileged() error {
	if f.elevated {
		return ErrElevated
	}
	return nil
}

func (f *fakePlatform) RelaunchUnprivileged() error {
	f.relaunched++
	if f.relaunch == nil {
		return ErrUnsupported
	}
	if f.relaunch == errRelaunchOK {
		return nil
	}
	return f.relaunch
}

var errRelaunchOK = errors.New("relaunch ok (test marker)")

func (f *fakePlatform) SingleInstance() (func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.running {
		return nil, ErrAlreadyRunning
	}
	f.running = true
	return func() { f.mu.Lock(); f.running = false; f.mu.Unlock() }, nil
}

func (f *fakePlatform) StopSignal() (<-chan struct{}, func(), error) {
	return f.stop, func() {}, nil
}

func (f *fakePlatform) StopRunning(time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopCalls++
	return nil
}

func (f *fakePlatform) EnableAutostart(exe string, args []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.autostart = append([]string{exe}, args...)
	return nil
}

func (f *fakePlatform) DisableAutostart() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.autostart = nil
	return nil
}

func (f *fakePlatform) StartDetached(exe string, args []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, append([]string{exe}, args...))
	return nil
}

func (f *fakePlatform) Notify(title, message string, isError bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notes = append(f.notes, message)
	if isError {
		f.errorNotes++
	}
}

func (f *fakePlatform) Confirm(title, message string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prompts = append(f.prompts, message)
	if len(f.answers) == 0 {
		return false
	}
	yes := f.answers[0]
	f.answers = f.answers[1:]
	return yes
}

func (f *fakePlatform) RegisterApp(exe, version string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.registered = exe
	return nil
}

func (f *fakePlatform) UnregisterApp() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.registered = ""
	return nil
}

func (f *fakePlatform) RunTray(ctx context.Context, t Tray) {
	f.mu.Lock()
	f.tray = &t
	f.mu.Unlock()
	<-ctx.Done()
}

func (f *fakePlatform) lastNote() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.notes) == 0 {
		return ""
	}
	return f.notes[len(f.notes)-1]
}

// linkedPlatform is a PC linked to a broker running in the test, as left by
// a successful link.
func linkedPlatform(t *testing.T) (*fakePlatform, *linktest.Watcher, string) {
	t.Helper()
	b := linktest.Start(t, nil)
	p := newFakePlatform(t)
	blob, _ := p.Protect([]byte(linktest.AgentPassword))
	dataDir, _ := p.DataDir()
	id := link.NewID()
	if err := saveLinkConfig(dataDir, LinkConfig{Broker: "mqtt://" + b.Addr, User: linktest.AgentUser, Password: blob, ID: id, Name: "Gaming PC"}); err != nil {
		t.Fatal(err)
	}
	p.autostart = []string{"agent.exe", "run"}
	return p, linktest.Watch(t, b.Addr, "doofer/#"), id
}

// waitOnline waits for the agent to say it is online on the broker.
func waitOnline(t *testing.T, w *linktest.Watcher, id string) {
	t.Helper()
	if _, ok := w.WaitFor(link.Topic(id, "status"), 5*time.Second, linktest.Is(link.StatusOnline)); !ok {
		t.Fatalf("the agent did not come online; got %v", w.Messages())
	}
}

func TestRunCommandStopsOnSignal(t *testing.T) {
	p, w, id := linkedPlatform(t)
	done := make(chan int, 1)
	go func() { done <- Main([]string{"run"}, p, Options{}) }()
	waitOnline(t, w, id)
	close(p.stop)
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not stop on the stop signal")
	}
	if p.autostart == nil {
		t.Fatal("a normal stop removed autostart")
	}
}

func TestRunCommandShowsItsStateInTheTray(t *testing.T) {
	p, w, id := linkedPlatform(t)
	done := make(chan int, 1)
	go func() { done <- Main([]string{"run"}, p, Options{Version: "1.2.3"}) }()
	waitOnline(t, w, id)
	waitUntil(t, "tray", func() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.tray != nil })
	p.mu.Lock()
	tray := p.tray
	p.mu.Unlock()
	if tray.Version != "1.2.3" || tray.ComputerName != "Gaming PC" {
		t.Fatalf("tray = %+v", tray)
	}
	if tray.CanUpdate {
		t.Fatal("updates offered without an update URL")
	}
	waitUntil(t, "connected state", func() bool {
		select {
		case st := <-tray.Status:
			return st.Connected
		default:
			return false
		}
	})
	tray.Quit()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Quit in the tray did not stop the agent")
	}
	if p.autostart == nil {
		t.Fatal("quitting removed autostart")
	}
}

func TestUninstallForgetsEverything(t *testing.T) {
	p, _, _ := linkedPlatform(t)
	p.registered = `C:\Doofer\doofer-agent.exe`
	if code := Main([]string{"uninstall"}, p, Options{}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	dataDir, _ := p.DataDir()
	if _, err := os.Stat(dataDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("data dir kept")
	}
	if p.autostart != nil || p.stopCalls != 1 || p.registered != "" {
		t.Fatalf("autostart %v, stop calls %d, registered %q", p.autostart, p.stopCalls, p.registered)
	}
	if !strings.Contains(p.lastNote(), "removed from this PC") {
		t.Fatalf("note = %q", p.lastNote())
	}
}

func TestRunCommandRefusals(t *testing.T) {
	t.Run("elevated", func(t *testing.T) {
		p, _, _ := linkedPlatform(t)
		p.elevated = true
		if code := Main(nil, p, Options{}); code != 1 || !strings.Contains(p.lastNote(), "not as administrator") {
			t.Fatalf("exit %d note %q", code, p.lastNote())
		}
	})
	t.Run("already running", func(t *testing.T) {
		p, _, _ := linkedPlatform(t)
		p.running = true
		if code := Main([]string{"run"}, p, Options{}); code != 0 || len(p.notes) != 0 {
			t.Fatalf("second instance: exit %d notes %v, want a silent exit", code, p.notes)
		}
	})
	t.Run("not linked", func(t *testing.T) {
		p := newFakePlatform(t)
		if code := Main([]string{"run"}, p, Options{}); code != 1 || !strings.Contains(p.lastNote(), "not linked to a broker yet") {
			t.Fatalf("exit %d note %q", code, p.lastNote())
		}
	})
	t.Run("password of another user", func(t *testing.T) {
		p := newFakePlatform(t)
		dataDir, _ := p.DataDir()
		saveLinkConfig(dataDir, LinkConfig{Broker: "mqtt://127.0.0.1:1", User: "u", Password: []byte("someone else's blob"), ID: link.NewID()})
		if code := Main([]string{"run"}, p, Options{}); code != 1 || !strings.Contains(p.lastNote(), "can't read its broker settings") {
			t.Fatalf("exit %d note %q", code, p.lastNote())
		}
	})
}

func TestRotatingLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.log")
	f, err := openRotatingFile(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for i := 0; i < 10; i++ {
		f.Write([]byte(strings.Repeat(strconv.Itoa(i), 30) + "\n"))
	}
	cur, _ := os.Stat(path)
	old, err := os.Stat(path + ".1")
	if err != nil || cur.Size() > 100 || old.Size() > 100 {
		t.Fatalf("rotation failed: current %d, old %v", cur.Size(), err)
	}
}

// The agent must never accept incoming connections: no listener anywhere in
// its non-test code.
func TestAgentOpensNoListeners(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	// Every package of the agent, except linktest: a broker for tests that
	// the agent binary must not contain (TestAgentBinaryHasNoTestBroker).
	sub, _ := filepath.Glob("*/*.go")
	files = append(files, sub...)
	main, _ := filepath.Glob("../../cmd/agent/*.go")
	if len(files) == 0 || len(main) == 0 {
		t.Fatal("no agent sources found")
	}
	for _, name := range append(files, main...) {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{"Listen", "Serve(", "ListenAndServe", "net/http/httptest"} {
			if bytes.Contains(src, []byte(forbidden)) {
				t.Errorf("%s uses %q: the agent must only make outbound connections", name, forbidden)
			}
		}
	}
}

// Started as administrator, a command starts itself again without
// administrator rights and does nothing itself; only if that fails does it
// tell the user.
func TestElevatedCommandRelaunchesUnprivileged(t *testing.T) {
	for _, args := range [][]string{{"link", "--broker", "mqtt://127.0.0.1:1", "--user", "u"}, {"run"}, {"approve"}, {"unlink"}} {
		p := newFakePlatform(t)
		p.elevated = true
		p.relaunch = errRelaunchOK
		if code := Main(args, p, Options{Stdin: strings.NewReader("pw\n")}); code != 0 {
			t.Fatalf("%v: exit %d, want 0 (%s)", args, code, p.lastNote())
		}
		if p.relaunched != 1 || len(p.notes) != 0 || p.autostart != nil || len(p.started) != 0 {
			t.Fatalf("%v: relaunched %d, notes %v, autostart %v, started %v", args, p.relaunched, p.notes, p.autostart, p.started)
		}
	}

	p := newFakePlatform(t)
	p.elevated = true
	p.relaunch = errors.New("access denied")
	if code := Main([]string{"run"}, p, Options{}); code != 1 {
		t.Fatalf("failed relaunch: exit %d, want 1", code)
	}
	if !strings.Contains(p.lastNote(), "not as administrator") || !strings.Contains(p.lastNote(), "access denied") {
		t.Fatalf("failed relaunch note: %q", p.lastNote())
	}
}

func TestRunCommandRestartsWhenTheTrayIconIsRefused(t *testing.T) {
	trayRetryPause = 0
	t.Setenv(trayAttemptEnv, "1")
	p, w, id := linkedPlatform(t)
	done := make(chan int, 1)
	go func() { done <- Main([]string{"run"}, p, Options{}) }()
	waitOnline(t, w, id)
	waitUntil(t, "tray", func() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.tray != nil })
	p.mu.Lock()
	tray := p.tray
	p.mu.Unlock()
	tray.NoTray()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a refused tray icon did not restart the agent")
	}
	p.mu.Lock()
	started := p.started
	p.mu.Unlock()
	if len(started) != 1 || started[0][len(started[0])-1] != "run" {
		t.Fatalf("started = %v", started)
	}
	if got := os.Getenv(trayAttemptEnv); got != "2" {
		t.Fatalf("next attempt = %q, want 2", got)
	}
}

func TestRunCommandStopsRetryingTheTrayIcon(t *testing.T) {
	t.Setenv(trayAttemptEnv, strconv.Itoa(maxTrayAttempts))
	p, w, id := linkedPlatform(t)
	done := make(chan int, 1)
	go func() { done <- Main([]string{"run"}, p, Options{}) }()
	waitOnline(t, w, id)
	waitUntil(t, "tray", func() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.tray != nil })
	p.mu.Lock()
	tray := p.tray
	p.mu.Unlock()
	tray.NoTray()
	time.Sleep(500 * time.Millisecond)
	select {
	case code := <-done:
		t.Fatalf("agent exited (%d) after the last tray attempt; it should keep running", code)
	default:
	}
	close(p.stop)
	<-done
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.started) != 0 {
		t.Fatalf("restarted again: %v", p.started)
	}
}
