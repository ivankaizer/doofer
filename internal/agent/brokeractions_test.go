package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ivankaizer/doofer/internal/action"
	"github.com/ivankaizer/doofer/internal/agent/link"
	"github.com/ivankaizer/doofer/internal/agent/link/linktest"
)

// controller drives an agent's broker actions the way Home Assistant will:
// it publishes definitions and presses and reads states and runs.
type controller struct {
	t       *testing.T
	w       *linktest.Watcher
	id      string
	dataDir string
	ran     atomic.Int32 // plans carried out
	release chan struct{}
	actions *brokerActions
	link    *link.Link
}

const pcID = "3f9c0a7d1e2b4c58"

func newController(t *testing.T) *controller {
	t.Helper()
	c := &controller{t: t, id: pcID, release: make(chan struct{})}
	return c.start(&Executor{planFunc: func(def action.Definition, vals map[string]string) (plan, error) {
		switch {
		case def.IsScreenshot():
			return plan{Shot: func(context.Context) (string, []byte, error) {
				c.ran.Add(1)
				return "1 monitor", []byte("\xff\xd8jpeg\xff\xd9"), nil
			}}, nil
		case def.Kind == action.KindPower:
			return plan{ReportFirst: true, Func: func(context.Context) (string, error) {
				c.ran.Add(1)
				return "", nil
			}}, nil
		case def.Name == "Slow":
			return plan{Func: func(ctx context.Context) (string, error) {
				c.ran.Add(1)
				select {
				case <-c.release:
				case <-ctx.Done():
				}
				return "slow done", nil
			}}, nil
		}
		return plan{Func: func(context.Context) (string, error) {
			c.ran.Add(1)
			return fmt.Sprintf("did %s with %v", def.Name, vals), nil
		}}, nil
	}})
}

// newControllerWith drives an agent whose executor is ex (a real one runs
// the actions for real).
func newControllerWith(t *testing.T, ex *Executor) *controller {
	t.Helper()
	c := &controller{t: t, id: pcID, release: make(chan struct{})}
	return c.start(ex)
}

func (c *controller) start(ex *Executor) *controller {
	t := c.t
	b := linktest.Start(t, nil)
	c.dataDir = t.TempDir()
	if ex.DataDir == "" {
		ex.DataDir = c.dataDir
	}
	c.w = linktest.Watch(t, b.Addr, "doofer/#")
	c.link = &link.Link{Settings: link.Settings{Broker: "mqtt://" + b.Addr, User: linktest.AgentUser, Password: linktest.AgentPassword, ID: pcID},
		MinBackoff: 50 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	c.actions = newBrokerActions(ctx, c.link, c.dataDir, ex, nil, nil)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); c.link.Run(ctx) }()
	go func() { defer wg.Done(); c.actions.run(ctx) }()
	t.Cleanup(func() {
		close(c.release)
		cancel()
		wg.Wait()
	})
	waitUntil(t, "link up", c.link.Connected)
	return c
}

func (c *controller) topic(suffix string) string { return link.Topic(c.id, suffix) }

func (c *controller) define(key, def string) {
	c.w.Publish(c.topic("actions/"+key+"/definition"), true, def)
}

// state waits for a state of key that satisfies ok.
func (c *controller) state(key string, ok func(stateMsg) bool) stateMsg {
	c.t.Helper()
	var got stateMsg
	_, found := c.w.WaitFor(c.topic("actions/"+key+"/state"), 5*time.Second, func(p string) bool {
		var s stateMsg
		if json.Unmarshal([]byte(p), &s) != nil {
			return false
		}
		got = s
		return ok(s)
	})
	if !found {
		c.t.Fatalf("no matching state for %s; last %+v; all %v", key, got, c.w.Messages())
	}
	return got
}

func is(state string) func(stateMsg) bool { return func(s stateMsg) bool { return s.State == state } }

func (c *controller) approve(key, hash string) {
	c.t.Helper()
	ap, _ := loadBrokerApprovals(c.dataDir)
	ap[key] = hash
	if err := saveBrokerApprovals(c.dataDir, ap); err != nil {
		c.t.Fatal(err)
	}
}

var runSeq atomic.Int64

func (c *controller) press(key, hash, params string, sentAt time.Time) string {
	id := fmt.Sprintf("run%d", runSeq.Add(1))
	if params == "" {
		params = "{}"
	}
	c.w.Publish(c.topic("run"), false, fmt.Sprintf(`{"run_id":%q,"key":%q,"hash":%q,"params":%s,"sent_at":%d}`, id, key, hash, params, sentAt.UnixMilli()))
	return id
}

// result waits for the final status of a run.
func (c *controller) result(runID string) runMsg {
	c.t.Helper()
	var r runMsg
	if _, ok := c.w.WaitFor(c.topic("runs/"+runID), 5*time.Second, func(p string) bool {
		return json.Unmarshal([]byte(p), &r) == nil && r.Status != "running"
	}); !ok {
		c.t.Fatalf("no result for %s; got %v", runID, c.w.Messages())
	}
	return r
}

const volumeDef = `{"name":"Volume","kind":"volume","mode":"set","level":"{level}","params":[{"name":"level","type":"int","min":0,"max":100}],"timeout_seconds":10}`

// approved defines key, approves it and returns its hash.
func (c *controller) approved(key, def string) string {
	c.t.Helper()
	c.define(key, def)
	st := c.state(key, is(statePending))
	c.approve(key, st.Hash)
	c.state(key, is(stateApproved))
	return st.Hash
}

func TestBrokerDefinitionStates(t *testing.T) {
	c := newController(t)
	c.define("volume", volumeDef)
	st := c.state("volume", is(statePending))
	var def action.Definition
	json.Unmarshal([]byte(volumeDef), &def)
	if st.Hash != action.KeyedHash("volume", def) || st.Fingerprint != action.Fingerprint(st.Hash) {
		t.Fatalf("state %+v", st)
	}
	c.approve("volume", st.Hash)
	c.state("volume", is(stateApproved))

	// An edit is a new version: pending again, with a new hash.
	c.define("volume", strings.Replace(volumeDef, `"timeout_seconds":10`, `"timeout_seconds":11`, 1))
	st2 := c.state("volume", func(s stateMsg) bool { return s.State == statePending && s.Hash != st.Hash })
	if st2.Hash == st.Hash {
		t.Fatal("edit kept the hash")
	}

	c.define("broken", `{"name":"Broken","kind":"volume","mode":"nope","timeout_seconds":10}`)
	if st := c.state("broken", is(stateInvalid)); st.Error == "" {
		t.Fatal("invalid without an error")
	}
	c.define("garbage", `{not json`)
	c.state("garbage", is(stateInvalid))
}

func TestBrokerRemovedDefinitionIsForgotten(t *testing.T) {
	c := newController(t)
	hash := c.approved("volume", volumeDef)
	r := c.result(c.press("volume", hash, `{"level":30}`, time.Now()))
	if r.Status != "ok" {
		t.Fatalf("run %+v", r)
	}
	c.define("volume", "") // removed
	waitUntil(t, "approval forgotten", func() bool {
		ap, _ := loadBrokerApprovals(c.dataDir)
		_, ok := ap["volume"]
		return !ok
	})
	if _, ok := c.w.WaitFor(c.topic("actions/volume/state"), 3*time.Second, linktest.Is("")); !ok {
		t.Error("state not deleted")
	}
	if _, ok := c.w.WaitFor(c.topic("actions/volume/last"), 3*time.Second, linktest.Is("")); !ok {
		t.Error("last not deleted")
	}
	// Defined again with the same content: pending, not approved.
	c.define("volume", volumeDef)
	c.state("volume", is(statePending))
}

func TestBrokerPressRuns(t *testing.T) {
	c := newController(t)
	hash := c.approved("volume", volumeDef)
	id := c.press("volume", hash, `{"level":30}`, time.Now())
	if _, ok := c.w.WaitFor(c.topic("runs/"+id), 5*time.Second, func(p string) bool { return strings.Contains(p, `"status":"running"`) }); !ok {
		t.Fatal("no running")
	}
	r := c.result(id)
	if r.Status != "ok" || r.Key != "volume" || r.Name != "Volume" || !strings.Contains(r.Output, "level:30") || r.StartedAt == 0 || r.FinishedAt < r.StartedAt {
		t.Fatalf("run %+v", r)
	}
	// The same value as a string works too.
	if r := c.result(c.press("volume", hash, `{"level":"40"}`, time.Now())); r.Status != "ok" || !strings.Contains(r.Output, "level:40") {
		t.Fatalf("string value: %+v", r)
	}
	// last is retained: a controller that starts later sees it.
	if _, ok := c.w.WaitFor(c.topic("actions/volume/last"), 3*time.Second, func(p string) bool { return strings.Contains(p, "level:40") }); !ok {
		t.Fatal("no last")
	}
}

func TestBrokerPressRefusals(t *testing.T) {
	c := newController(t)
	hash := c.approved("volume", volumeDef)
	c.define("pending", `{"name":"Pending","kind":"keys","keys":"f10","timeout_seconds":5}`)
	pendingHash := c.state("pending", is(statePending)).Hash
	c.define("broken", `{"name":"Broken","kind":"volume","mode":"nope","timeout_seconds":10}`)
	c.state("broken", is(stateInvalid))

	cases := []struct {
		name, key, hash, params string
		sent                    time.Time
		want                    string
	}{
		{"unknown key", "nope", hash, "", time.Now(), "no action"},
		{"not approved", "pending", pendingHash, "", time.Now(), "not approved here"},
		{"invalid", "broken", "x", "", time.Now(), "invalid"},
		{"other version", "volume", strings.Repeat("0", 64), `{"level":30}`, time.Now(), "another version"},
		{"bad value", "volume", hash, `{"level":300}`, time.Now(), "level"},
		{"missing value", "volume", hash, `{}`, time.Now(), "level"},
		{"object value", "volume", hash, `{"level":{"x":1}}`, time.Now(), "string or a number"},
		{"stale", "volume", hash, `{"level":30}`, time.Now().Add(-20 * time.Second), "old"},
		{"from the future", "volume", hash, `{"level":30}`, time.Now().Add(20 * time.Second), "future"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := c.ran.Load()
			r := c.result(c.press(tc.key, tc.hash, tc.params, tc.sent))
			if r.Status != "failed" || !strings.HasPrefix(r.Error, "Refused by the PC: ") || !strings.Contains(r.Error, tc.want) {
				t.Fatalf("run %+v, want a refusal mentioning %q", r, tc.want)
			}
			time.Sleep(50 * time.Millisecond)
			if c.ran.Load() != before {
				t.Fatal("something ran")
			}
		})
	}
}

func TestBrokerEditedActionDoesNotRunUntilApprovedAgain(t *testing.T) {
	c := newController(t)
	old := c.approved("volume", volumeDef)
	c.define("volume", strings.Replace(volumeDef, `"max":100`, `"max":90`, 1))
	c.state("volume", func(s stateMsg) bool { return s.State == statePending && s.Hash != old })
	before := c.ran.Load()
	for _, h := range []string{old} {
		if r := c.result(c.press("volume", h, `{"level":30}`, time.Now())); r.Status != "failed" {
			t.Fatalf("an edited action ran before approval: %+v", r)
		}
	}
	if c.ran.Load() != before {
		t.Fatal("ran")
	}
}

func TestBrokerDuplicatePressRunsOnce(t *testing.T) {
	c := newController(t)
	hash := c.approved("volume", volumeDef)
	msg := fmt.Sprintf(`{"run_id":"dup1","key":"volume","hash":%q,"params":{"level":5},"sent_at":%d}`, hash, time.Now().UnixMilli())
	c.w.Publish(c.topic("run"), false, msg)
	c.w.Publish(c.topic("run"), false, msg)
	c.result("dup1")
	time.Sleep(300 * time.Millisecond)
	if n := c.ran.Load(); n != 1 {
		t.Fatalf("ran %d times", n)
	}
}

func TestBrokerTooManyRunsAtOnce(t *testing.T) {
	c := newController(t)
	hash := c.approved("slow", `{"name":"Slow","kind":"keys","keys":"f10","timeout_seconds":30}`)
	for i := 0; i < 4; i++ {
		c.press("slow", hash, "", time.Now())
	}
	waitUntil(t, "four running", func() bool { return c.ran.Load() == 4 })
	r := c.result(c.press("slow", hash, "", time.Now()))
	if r.Status != "failed" || !strings.Contains(r.Error, "too many runs") {
		t.Fatalf("fifth run %+v", r)
	}
}

func TestBrokerScreenshotImageComesFirst(t *testing.T) {
	c := newController(t)
	hash := c.approved("shot", `{"name":"Screenshot","kind":"info","mode":"screenshot","timeout_seconds":20}`)
	id := c.press("shot", hash, "", time.Now())
	r := c.result(id)
	if r.Status != "ok" || !r.Image {
		t.Fatalf("run %+v", r)
	}
	var img, final = -1, -1
	for i, m := range c.w.Messages() {
		if m.Topic == c.topic("runs/"+id+"/image") && img < 0 {
			img = i
			if m.Payload != "\xff\xd8jpeg\xff\xd9" {
				t.Errorf("image payload %q", m.Payload)
			}
		}
		if m.Topic == c.topic("runs/"+id) && !strings.Contains(m.Payload, "running") {
			final = i
		}
	}
	if img < 0 || img > final {
		t.Fatalf("image at %d, final at %d", img, final)
	}
	if _, ok := c.w.WaitFor(c.topic("actions/shot/last"), 2*time.Second, func(p string) bool { return strings.Contains(p, `"image":true`) }); !ok {
		t.Error("last missing")
	}
}

func TestBrokerPowerReportsFirst(t *testing.T) {
	c := newController(t)
	hash := c.approved("sleep", `{"name":"Sleep","kind":"power","mode":"sleep","timeout_seconds":10}`)
	r := c.result(c.press("sleep", hash, "", time.Now()))
	if r.Status != "ok" || r.Output != "Sent to the computer." {
		t.Fatalf("run %+v", r)
	}
	waitUntil(t, "power ran", func() bool { return c.ran.Load() == 1 })
}

func TestBrokerInfoAnnouncesActions(t *testing.T) {
	c := newController(t)
	m, ok := c.w.WaitFor(c.topic("info"), 3*time.Second, func(string) bool { return true })
	if !ok {
		t.Fatal("no info")
	}
	var info link.Info
	json.Unmarshal([]byte(m.Payload), &info)
	if len(info.Features) != 1 || info.Features[0] != "actions" {
		t.Fatalf("features %v", info.Features)
	}
}

func TestApproveCommandOverTheBroker(t *testing.T) {
	b := linktest.Start(t, nil)
	p := newFakePlatform(t)
	if code := Main(linkArgs(b.Addr, "--name", "Gaming PC"), p, pw(linktest.AgentPassword)); code != 0 {
		t.Fatalf("link: %s", p.lastNote())
	}
	dataDir, _ := p.DataDir()
	lcfg, _, _ := loadLinkConfig(dataDir, p)
	w := linktest.Watch(t, b.Addr, "doofer/#")
	def := func(key, body string) { w.Publish(link.Topic(lcfg.ID, "actions/"+key+"/definition"), true, body) }
	def("volume", volumeDef)
	def("sleep", `{"name":"Sleep","kind":"power","mode":"sleep","timeout_seconds":10}`)
	def("broken", `{"name":"Broken","kind":"volume","mode":"nope","timeout_seconds":10}`)
	// An approval of an action that is gone is dropped.
	saveBrokerApprovals(dataDir, map[string]string{"gone": "abc"})

	collectQuiet, collectMax = 300*time.Millisecond, 2*time.Second
	p.answers = []bool{false, true} // sleep: no; volume: yes (keys in order)
	if code := Main([]string{"approve"}, p, Options{}); code != 0 {
		t.Fatalf("approve: exit %d: %s", code, p.lastNote())
	}
	if len(p.prompts) != 2 || !strings.Contains(p.prompts[0], "Key: sleep") || !strings.Contains(p.prompts[1], "Key: volume") {
		t.Fatalf("prompts %q", p.prompts)
	}
	var vd action.Definition
	json.Unmarshal([]byte(volumeDef), &vd)
	ap, _ := loadBrokerApprovals(dataDir)
	if len(ap) != 1 || ap["volume"] != action.KeyedHash("volume", vd) {
		t.Fatalf("approvals %v", ap)
	}
	if !strings.Contains(p.lastNote(), "1 approved, 1 skipped") || !strings.Contains(p.lastNote(), "1 invalid") {
		t.Fatalf("note %q", p.lastNote())
	}
	// Nothing left to approve but the one that was skipped.
	p.prompts, p.answers = nil, nil
	Main([]string{"approve"}, p, Options{})
	if len(p.prompts) != 1 || !strings.Contains(p.prompts[0], "Key: sleep") {
		t.Fatalf("second round prompts %q", p.prompts)
	}
}

func TestBrokerValues(t *testing.T) {
	got, err := values(map[string]json.RawMessage{"a": json.RawMessage(`30`), "b": json.RawMessage(`"x"`), "c": json.RawMessage(`1.5`)})
	if err != nil || got["a"] != "30" || got["b"] != "x" || got["c"] != "1.5" {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := values(map[string]json.RawMessage{"a": json.RawMessage(`[1]`)}); err == nil {
		t.Fatal("array accepted")
	}
	if _, err := values(map[string]json.RawMessage{"a": json.RawMessage(`true`)}); err == nil || errors.Is(err, nil) {
		t.Fatal("bool accepted")
	}
}

// waitUntil polls cond for up to 5 s.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
