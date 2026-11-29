package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ivankaizer/doofer/internal/agent/link"
	"github.com/ivankaizer/doofer/internal/agent/link/linktest"
)

func linkArgs(addr string, extra ...string) []string {
	return append([]string{"link", "--broker", "mqtt://" + addr, "--user", linktest.AgentUser}, extra...)
}

func pw(s string) Options { return Options{Stdin: strings.NewReader(s + "\n")} }

func TestLinkCommand(t *testing.T) {
	b := linktest.Start(t, nil)
	p := newFakePlatform(t)
	if code := Main(linkArgs(b.Addr, "--name", "Gaming PC"), p, pw(linktest.AgentPassword)); code != 0 {
		t.Fatalf("exit %d: %s", code, p.lastNote())
	}
	dataDir, _ := p.DataDir()
	raw, err := os.ReadFile(filepath.Join(dataDir, "link.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(linktest.AgentPassword)) {
		t.Fatal("the password is stored in plain text")
	}
	var c LinkConfig
	json.Unmarshal(raw, &c)
	if c.Broker != "mqtt://"+b.Addr || c.User != linktest.AgentUser || c.Name != "Gaming PC" || !link.ValidID(c.ID) {
		t.Fatalf("saved %+v", c)
	}
	_, s, err := loadLinkConfig(dataDir, p)
	if err != nil || s.Password != linktest.AgentPassword {
		t.Fatalf("load: %v, password round trip %v", err, s.Password == linktest.AgentPassword)
	}
	if p.autostart == nil || len(p.started) != 1 || p.started[0][len(p.started[0])-1] != "run" || p.stopCalls != 1 {
		t.Fatalf("autostart %v started %v stops %d", p.autostart, p.started, p.stopCalls)
	}
	if !strings.Contains(p.lastNote(), c.ID) {
		t.Errorf("the note does not give the computer id: %q", p.lastNote())
	}

	// Linking again keeps the id and the name.
	if code := Main(linkArgs(b.Addr), p, pw(linktest.AgentPassword)); code != 0 {
		t.Fatalf("relink: exit %d: %s", code, p.lastNote())
	}
	c2, _, _ := loadLinkConfig(dataDir, p)
	if c2.ID != c.ID || c2.Name != "Gaming PC" {
		t.Fatalf("relink changed id/name: %+v", c2)
	}
}

func TestLinkCommandSavesNothingOnFailure(t *testing.T) {
	b := linktest.Start(t, nil)
	cases := []struct {
		name string
		args []string
		opts Options
		note string
	}{
		{"wrong password", linkArgs(b.Addr), pw("nope"), "refused the user name or password"},
		{"unreachable", linkArgs("127.0.0.1:1"), pw("x"), "can't connect"},
		{"public plain mqtt", []string{"link", "--broker", "mqtt://8.8.8.8", "--user", "u"}, pw("x"), "outside the home network"},
		{"no password", linkArgs(b.Addr), Options{Stdin: strings.NewReader("")}, "no password"},
		{"bad address", []string{"link", "--broker", "http://ha", "--user", "u"}, pw("x"), "must look like"},
		{"ca without mqtts", linkArgs(b.Addr, "--ca", "x.pem"), pw("x"), "--ca only"},
		{"missing user", []string{"link", "--broker", "mqtt://" + b.Addr}, pw("x"), "--broker URL --user NAME"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := newFakePlatform(t)
			if code := Main(c.args, p, c.opts); code == 0 || !strings.Contains(p.lastNote(), c.note) {
				t.Fatalf("exit %d note %q, want %q", code, p.lastNote(), c.note)
			}
			dataDir, _ := p.DataDir()
			if _, err := os.Stat(filepath.Join(dataDir, "link.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("settings saved after a failed link")
			}
			if p.autostart != nil || len(p.started) != 0 {
				t.Fatal("the agent was set up after a failed link")
			}
		})
	}
}

func TestRunCommandWithOnlyABrokerLink(t *testing.T) {
	b := linktest.Start(t, nil)
	w := linktest.Watch(t, b.Addr, "doofer/#")
	p := newFakePlatform(t)
	if code := Main(linkArgs(b.Addr), p, pw(linktest.AgentPassword)); code != 0 {
		t.Fatalf("link: exit %d: %s", code, p.lastNote())
	}
	dataDir, _ := p.DataDir()
	c, _, _ := loadLinkConfig(dataDir, p)

	done := make(chan int, 1)
	go func() { done <- Main([]string{"run"}, p, Options{Version: "1.2.3"}) }()
	m, ok := w.WaitFor(link.Topic(c.ID, "info"), 5*time.Second, func(string) bool { return true })
	if !ok {
		t.Fatalf("no info; got %v", w.Messages())
	}
	var info link.Info
	json.Unmarshal([]byte(m.Payload), &info)
	if info.Name != "DESKTOP-TEST" || info.Hostname != "DESKTOP-TEST" || info.Platform != "windows" || info.Version != "1.2.3" {
		t.Errorf("info %+v", info)
	}
	if _, ok := w.WaitFor(link.Topic(c.ID, "status"), 5*time.Second, linktest.Is(link.StatusOnline)); !ok {
		t.Fatal("not online")
	}
	waitUntil(t, "tray shows connected", func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.tray == nil {
			return false
		}
		select {
		case st := <-p.tray.Status:
			return st.Connected
		default:
			return false
		}
	})
	p.mu.Lock()
	report := p.tray.Diagnostics()
	p.mu.Unlock()
	if !strings.Contains(report, "Broker: mqtt://"+b.Addr+" as "+linktest.AgentUser) ||
		strings.Contains(report, linktest.AgentPassword) {
		t.Errorf("diagnostics:\n%s", report)
	}

	close(p.stop)
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("run exit %d: %s", code, p.lastNote())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("run did not stop")
	}
	if _, ok := w.WaitFor(link.Topic(c.ID, "status"), 2*time.Second, linktest.Is(link.StatusOffline)); !ok {
		t.Error("no offline after the agent stopped")
	}
	log, _ := os.ReadFile(filepath.Join(dataDir, "agent.log"))
	if bytes.Contains(log, []byte(linktest.AgentPassword)) {
		t.Fatal("the password is in the log")
	}
}

func TestUnlinkCommand(t *testing.T) {
	b := linktest.Start(t, nil)
	p := newFakePlatform(t)
	if code := Main(linkArgs(b.Addr), p, pw(linktest.AgentPassword)); code != 0 {
		t.Fatalf("link: %s", p.lastNote())
	}
	dataDir, _ := p.DataDir()
	_, s, _ := loadLinkConfig(dataDir, p)
	// Something retained, as a running agent would have left it.
	w := linktest.Watch(t, b.Addr, "doofer/#")
	w.Publish(link.Topic(s.ID, "status"), true, "online")

	if code := Main([]string{"unlink"}, p, Options{}); code != 0 {
		t.Fatalf("unlink: exit %d: %s", code, p.lastNote())
	}
	if _, err := os.Stat(filepath.Join(dataDir, "link.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("settings kept after unlink")
	}
	if p.autostart != nil {
		t.Fatal("autostart kept with nothing set up")
	}
	late := linktest.Watch(t, b.Addr, "doofer/#")
	time.Sleep(300 * time.Millisecond)
	for _, m := range late.Messages() {
		if m.Payload != "" {
			t.Errorf("still on the broker after unlink: %v", m)
		}
	}
	if code := Main([]string{"unlink"}, p, Options{}); code != 0 || !strings.Contains(p.lastNote(), "not linked") {
		t.Fatalf("second unlink: exit %d %q", code, p.lastNote())
	}
}

// The test broker must never end up in the agent binary.
func TestAgentBinaryHasNoTestBroker(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go command")
	}
	for _, goos := range []string{"windows", "linux"} {
		cmd := exec.Command(goBin, "list", "-deps", "../../cmd/agent")
		cmd.Env = append(os.Environ(), "GOOS="+goos)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list: %v", err)
		}
		for _, bad := range []string{"mochi-mqtt", "linktest", "net/http/httptest"} {
			if bytes.Contains(out, []byte(bad)) {
				t.Errorf("GOOS=%s: the agent depends on %s", goos, bad)
			}
		}
	}
}
