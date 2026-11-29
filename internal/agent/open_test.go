package agent

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ivankaizer/doofer/internal/action"
)

func openLinkDef(id int64) action.Definition {
	d := action.OpenLinkPreset.Def
	d.ActionID, d.Version = id, 1
	return d
}

// The PC checks a link itself: the approved "Open link" action opens web
// addresses only, whatever the controller sends. Every value here is
// refused before a plan is made, on any operating system, so nothing is ever
// opened by this test. That a good link is planned is checked, without
// running the plan, in open_windows_test.go.
func TestPCRefusesALinkThatIsNotAWebAddress(t *testing.T) {
	c := newControllerWith(t, &Executor{DataDir: t.TempDir()})
	def, _ := json.Marshal(openLinkDef(0))
	hash := c.approved("open_link", string(def))
	for _, v := range []string{
		"file:///C:/Windows/System32/calc.exe",
		"javascript:alert(1)",
		"steam://run/1",
		"ms-settings:",
		`C:\Windows\System32\calc.exe`,
		"calc.exe",
		"https://user:pw@evil.example/",
		// Web addresses, but not in normalized form: the PC refuses them
		// instead of repairing them.
		`https://example.com/" --no-sandbox "`,
		"https://example.com/a b",
		" https://example.com/",
		"HTTPS://EXAMPLE.COM/",
		"",
	} {
		params, _ := json.Marshal(map[string]string{"url": v})
		r := c.result(c.press("open_link", hash, string(params), time.Now()))
		if r.Status != "failed" || !strings.Contains(r.Error, "Refused by the PC") {
			t.Errorf("%q: result %+v, want refused by the PC", v, r)
		}
	}
	// The approval is for exactly this action: the same key with a fixed
	// target is another version, never approved.
	other := openLinkDef(0)
	other.Target, other.Params = "calc.exe", nil
	b, _ := json.Marshal(other)
	c.define("open_link", string(b))
	st := c.state("open_link", func(s stateMsg) bool { return s.State == statePending && s.Hash != hash })
	if r := c.result(c.press("open_link", st.Hash, "", time.Now())); r.Status != "failed" || !strings.Contains(r.Error, "not approved here") {
		t.Errorf("edited target: %+v", r)
	}
}
