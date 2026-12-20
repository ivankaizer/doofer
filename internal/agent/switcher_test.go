package agent

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ivankaizer/doofer/internal/agent/link/linktest"
)

// fakeDesktop stands in for the Alt-Tab list and the foreground.
type fakeDesktop struct {
	mu      sync.Mutex
	list    []window
	focused []string
	fail    error
}

func (d *fakeDesktop) set(list ...window) {
	d.mu.Lock()
	d.list = list
	d.mu.Unlock()
}

func (d *fakeDesktop) focusedIDs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.focused...)
}

func useFakeDesktop(t *testing.T, list ...window) *fakeDesktop {
	d := &fakeDesktop{list: list}
	oldList, oldFocus := listWindows, focusWindow
	listWindows = func(max int) ([]window, error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if len(d.list) > max {
			return append([]window(nil), d.list[:max]...), nil
		}
		return append([]window(nil), d.list...), nil
	}
	focusWindow = func(w window) error {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.fail != nil {
			return d.fail
		}
		d.focused = append(d.focused, w.ID)
		return nil
	}
	t.Cleanup(func() { listWindows, focusWindow = oldList, oldFocus })
	return d
}

const windowsDef = `{"name":"Windows","kind":"windows","timeout_seconds":5}`

var (
	editor  = window{ID: "1001", Title: "notes.txt - Editor", App: "notepad", Icon: []byte("\x89PNG editor")}
	browser = window{ID: "2002", Title: "News - Browser", App: "brave", Icon: []byte("\x89PNG browser")}
	files   = window{ID: "3003", Title: "Downloads", App: "explorer"}
)

// windowsList waits for a published list that satisfies ok.
func (c *controller) windowsList(ok func(windowsMsg) bool) windowsMsg {
	c.t.Helper()
	var got windowsMsg
	if _, found := c.w.WaitFor(c.topic("windows"), 5*time.Second, func(p string) bool {
		got = windowsMsg{}
		return p != "" && json.Unmarshal([]byte(p), &got) == nil && ok(got)
	}); !found {
		c.t.Fatalf("no matching windows list; last %+v; all %v", got, c.w.Messages())
	}
	return got
}

func titles(m windowsMsg) string {
	var out []string
	for _, w := range m.Windows {
		out = append(out, w.Title)
	}
	return strings.Join(out, " | ")
}

func TestWindowsListedOnlyWhileApproved(t *testing.T) {
	useFakeDesktop(t, editor, browser, files)
	c := newControllerWith(t, &Executor{})
	c.define("windows", windowsDef)
	st := c.state("windows", is(statePending))

	// Pending: nothing but an empty (cleared) retained list.
	time.Sleep(3 * windowsEvery)
	for _, m := range c.w.Messages() {
		if m.Topic == c.topic("windows") && m.Payload != "" {
			t.Fatalf("listed before approval: %s", m.Payload)
		}
		if strings.HasPrefix(m.Topic, c.topic("icons/")) {
			t.Fatalf("icon before approval: %s", m.Topic)
		}
	}

	c.approve("windows", st.Hash)
	got := c.windowsList(func(m windowsMsg) bool { return len(m.Windows) == 3 })
	if titles(got) != "notes.txt - Editor | News - Browser | Downloads" {
		t.Fatalf("order: %s", titles(got))
	}
	if got.Windows[0].ID != "1001" || got.Windows[0].App != "notepad" || got.Windows[2].Icon != "" {
		t.Fatalf("entries: %+v", got.Windows)
	}
	// Each icon is on icons/<id>, retained, as the PNG itself.
	icon := got.Windows[1].Icon
	if icon != iconID(browser.Icon) {
		t.Fatalf("icon id %q", icon)
	}
	if _, ok := c.w.WaitFor(c.topic("icons/"+icon), 3*time.Second, linktest.Is(string(browser.Icon))); !ok {
		t.Fatal("no icon")
	}

	// Removing the action clears the list.
	c.define("windows", "")
	if _, ok := c.w.WaitFor(c.topic("windows"), 5*time.Second, linktest.Is("")); !ok {
		t.Fatal("list not cleared")
	}
	// The approval is forgotten too (and its file written before the test ends).
	waitUntil(t, "approval forgotten", func() bool {
		ap, _ := loadBrokerApprovals(c.dataDir)
		_, ok := ap["windows"]
		return !ok
	})
	if _, ok := c.w.WaitFor(c.topic("actions/windows/state"), 3*time.Second, linktest.Is("")); !ok {
		t.Fatal("state not deleted")
	}
}

func TestWindowsListFollowsTheDesktop(t *testing.T) {
	d := useFakeDesktop(t, editor, browser)
	c := newControllerWith(t, &Executor{})
	c.approved("windows", windowsDef)
	c.windowsList(func(m windowsMsg) bool { return titles(m) == "notes.txt - Editor | News - Browser" })
	d.set(browser, editor, files)
	c.windowsList(func(m windowsMsg) bool { return titles(m) == "News - Browser | notes.txt - Editor | Downloads" })
}

func TestWindowsPressFocusesOnlyAListedWindow(t *testing.T) {
	d := useFakeDesktop(t, editor, browser)
	c := newControllerWith(t, &Executor{})
	hash := c.approved("windows", windowsDef)

	r := c.result(c.press("windows", hash, `{"window":"2002"}`, time.Now()))
	if r.Status != "ok" || r.Output != "In front: News - Browser" {
		t.Fatalf("run %+v", r)
	}
	if f := d.focusedIDs(); len(f) != 1 || f[0] != "2002" {
		t.Fatalf("focused %v", f)
	}

	// A window that is not (or no longer) in the Alt-Tab list.
	if r := c.result(c.press("windows", hash, `{"window":"3003"}`, time.Now())); r.Status != "failed" || !strings.Contains(r.Error, "no longer in the Alt-Tab list") {
		t.Fatalf("unlisted: %+v", r)
	}
	// Values that are not a window id are refused before anything runs.
	for _, params := range []string{`{}`, `{"window":"notepad"}`, `{"window":"1001","x":1}`, `{"hwnd":"1001"}`} {
		if r := c.result(c.press("windows", hash, params, time.Now())); r.Status != "failed" || !strings.HasPrefix(r.Error, "Refused by the PC") {
			t.Fatalf("%s: %+v", params, r)
		}
	}
	// A number works as well as a string.
	if r := c.result(c.press("windows", hash, `{"window":1001}`, time.Now())); r.Status != "ok" {
		t.Fatalf("number: %+v", r)
	}
	if f := d.focusedIDs(); len(f) != 2 || f[1] != "1001" {
		t.Fatalf("focused %v", f)
	}

	// When Windows refuses, the run says so.
	d.mu.Lock()
	d.fail = errors.New("windows did not let it come to the front")
	d.mu.Unlock()
	if r := c.result(c.press("windows", hash, `{"window":"1001"}`, time.Now())); r.Status != "failed" || !strings.Contains(r.Error, "did not let") {
		t.Fatalf("refused focus: %+v", r)
	}
}

func TestWindowsPressNeedsApproval(t *testing.T) {
	d := useFakeDesktop(t, editor)
	c := newControllerWith(t, &Executor{})
	c.define("windows", windowsDef)
	st := c.state("windows", is(statePending))
	if r := c.result(c.press("windows", st.Hash, `{"window":"1001"}`, time.Now())); r.Status != "failed" || !strings.Contains(r.Error, "not approved") {
		t.Fatalf("run %+v", r)
	}
	if f := d.focusedIDs(); len(f) != 0 {
		t.Fatalf("focused %v", f)
	}
}
