package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/ivankaizer/doofer/internal/action"
)

// The window switcher (an action of kind "windows", see
// spec/SPEC-window-switcher.md): while such an action is approved, the
// agent publishes the first windows of the Alt-Tab list on windows (titles,
// app names, icon ids) and each icon once on icons/<id>; a press brings the
// window it names to the front, if that window is in the Alt-Tab list.

// window is one entry of the Alt-Tab list.
type window struct {
	ID    string // the window handle, in decimal
	Title string
	App   string // the program's file name without .exe
	Icon  []byte // PNG; nil when the window has none
}

// windowsMsg is the retained payload of windows.
type windowsMsg struct {
	Windows []windowEntry `json:"windows"`
}

type windowEntry struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	App   string `json:"app"`
	Icon  string `json:"icon,omitempty"` // the id of icons/<id>
}

// windowsEvery is how often the agent looks at the Alt-Tab list.
const windowsEvery = 700 * time.Millisecond

// The platform's switcher; tests replace them.
var (
	listWindows = platformListWindows
	focusWindow = platformFocusWindow
)

func iconID(png []byte) string {
	sum := sha256.Sum256(png)
	return hex.EncodeToString(sum[:8])
}

// focusListed brings the window with this id to the front, only if it is
// in the Alt-Tab list right now: a press can't reach a hidden window or one
// the controller was never shown.
func focusListed(id string) (string, error) {
	list, err := listWindows(action.MaxWindows)
	if err != nil {
		return "", err
	}
	for _, w := range list {
		if w.ID == id {
			if err := focusWindow(w); err != nil {
				return "", err
			}
			return "In front: " + w.Title, nil
		}
	}
	return "", errors.New("that window is no longer in the Alt-Tab list")
}

// windowsPlan is the plan of a press of a windows action.
func windowsPlan(values map[string]string) plan {
	id := values[action.WindowParam]
	return plan{Func: func(context.Context) (string, error) { return focusListed(id) }}
}

// windowsApproved reports whether this PC has an approved windows action.
func (b *brokerActions) windowsApproved() bool {
	b.mu.Lock()
	var keys []string
	hashes := map[string]string{}
	for k, p := range b.proposals {
		if p.err == nil && p.def.Kind == action.KindWindows {
			keys = append(keys, k)
			hashes[k] = p.hash
		}
	}
	b.mu.Unlock()
	if len(keys) == 0 {
		return false
	}
	approvals, err := loadBrokerApprovals(b.dataDir)
	if err != nil {
		return false
	}
	for _, k := range keys {
		if approvals[k] == hashes[k] {
			return true
		}
	}
	return false
}

// watchWindows publishes the Alt-Tab list while a windows action is
// approved, whenever it changes, and clears it when there is none (also a
// list a former run of the agent left retained).
func (b *brokerActions) watchWindows(ctx context.Context) {
	var (
		last      []byte              // the payload of windows the broker has; nil: unknown
		icons     = map[string]bool{} // icons sent on this connection
		connected bool
		failed    bool
	)
	cleared := []byte{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(windowsEvery):
		}
		if !b.link.Connected() {
			connected = false
			continue
		}
		if !connected { // a new connection: say everything again
			connected, last, icons = true, nil, map[string]bool{}
		}
		if !b.windowsApproved() {
			if last == nil || len(last) > 0 {
				if err := b.link.Publish("windows", true, nil); err == nil {
					last = cleared
				}
			}
			continue
		}
		list, err := listWindows(action.MaxWindows)
		if err != nil {
			if !failed {
				b.log.Warn("the Alt-Tab list can't be read", "err", err)
				failed = true
			}
			continue
		}
		failed = false
		msg := windowsMsg{Windows: make([]windowEntry, 0, len(list))}
		for _, w := range list {
			e := windowEntry{ID: w.ID, Title: w.Title, App: w.App}
			if len(w.Icon) > 0 {
				e.Icon = iconID(w.Icon)
				if !icons[e.Icon] {
					if err := b.link.Publish("icons/"+e.Icon, true, w.Icon); err != nil {
						e.Icon = ""
					} else {
						icons[e.Icon] = true
					}
				}
			}
			msg.Windows = append(msg.Windows, e)
		}
		body, _ := json.Marshal(msg)
		if bytes.Equal(body, last) {
			continue
		}
		if err := b.link.Publish("windows", true, body); err != nil {
			b.log.Warn("publish windows", "err", err)
			continue
		}
		last = body
	}
}
