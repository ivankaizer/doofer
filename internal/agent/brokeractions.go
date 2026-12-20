package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ivankaizer/doofer/internal/action"
	"github.com/ivankaizer/doofer/internal/agent/link"
)

// The agent's side of the action protocol over the broker (see
// spec/SPEC-agent-actions.md): a controller proposes definitions under keys
// and presses them; the PC runs a press only if exactly that version was
// approved here.

const (
	maxBrokerActions    = 64
	maxDefinitionBytes  = 96 << 10
	maxPressBytes       = 16 << 10
	pressMaxAge         = 15 * time.Second
	pressMaxAhead       = 15 * time.Second
	rememberRunIDs      = 512
	approvalsCheckEvery = 2 * time.Second
	brokerApprovalsFile = "approvals-broker.json"
)

// States of a definition, published on actions/<key>/state.
const (
	stateApproved = "approved"
	statePending  = "pending"
	stateInvalid  = "invalid"
)

// stateMsg is the payload of actions/<key>/state.
type stateMsg struct {
	State       string `json:"state"`
	Hash        string `json:"hash"`
	Fingerprint string `json:"fingerprint"`
	Error       string `json:"error,omitempty"`
}

// press is the payload of run.
type press struct {
	RunID  string                     `json:"run_id"`
	Key    string                     `json:"key"`
	Hash   string                     `json:"hash"`
	Params map[string]json.RawMessage `json:"params"`
	SentAt int64                      `json:"sent_at"`
}

// runMsg is the payload of runs/<run_id> and actions/<key>/last.
type runMsg struct {
	RunID      string `json:"run_id"`
	Key        string `json:"key"`
	Name       string `json:"name"`
	Status     string `json:"status"` // running, ok, failed
	ExitCode   *int   `json:"exit_code,omitempty"`
	Output     string `json:"output"`
	Error      string `json:"error"`
	Image      bool   `json:"image"`
	StartedAt  int64  `json:"started_at,omitempty"`
	FinishedAt int64  `json:"finished_at,omitempty"`
}

// proposal is a definition as it arrived, checked and hashed.
type proposal struct {
	def  action.Definition
	hash string
	err  error // validation
}

// brokerActions carries out the protocol on one link.
type brokerActions struct {
	link    *link.Link
	dataDir string
	exec    *Executor
	log     *slog.Logger
	diag    *Diag
	now     func() time.Time

	runCtx context.Context
	sem    chan struct{}
	runs   sync.WaitGroup

	mu        sync.Mutex
	proposals map[string]proposal
	seen      map[string]bool
	seenOrder []string
}

// newBrokerActions attaches the protocol to l. Runs started by presses live
// in ctx: they are stopped (their processes killed) when it ends.
func newBrokerActions(ctx context.Context, l *link.Link, dataDir string, exec *Executor, log *slog.Logger, diag *Diag) *brokerActions {
	const maxRuns = 4
	b := &brokerActions{link: l, dataDir: dataDir, exec: exec, log: log, diag: diag, now: time.Now,
		runCtx: ctx, sem: make(chan struct{}, maxRuns),
		proposals: map[string]proposal{}, seen: map[string]bool{}}
	if b.log == nil {
		b.log = slog.New(slog.DiscardHandler)
	}
	l.Info.Features = append(l.Info.Features, "actions", "windows")
	l.Handle("actions/+/definition", b.onDefinition)
	l.Handle("run", b.onPress)
	return b
}

// run serves presses until ctx ends: it watches the approvals file, so an
// approval made by `approve` shows in the states within a couple of
// seconds, and waits for runs in flight before it returns.
func (b *brokerActions) run(ctx context.Context) {
	defer b.runs.Wait()
	watched := make(chan struct{})
	go func() { defer close(watched); b.watchWindows(ctx) }()
	defer func() { <-watched }()
	last := approvalsStamp(b.dataDir)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(approvalsCheckEvery):
		}
		if stamp := approvalsStamp(b.dataDir); stamp != last {
			last = stamp
			b.republish()
		}
	}
}

func approvalsStamp(dataDir string) string {
	st, err := os.Stat(filepath.Join(dataDir, brokerApprovalsFile))
	if err != nil {
		return ""
	}
	return fmt.Sprint(st.ModTime().UnixNano(), st.Size())
}

// republish sends the state of every known definition again.
func (b *brokerActions) republish() {
	approvals, err := loadBrokerApprovals(b.dataDir)
	if err != nil {
		b.log.Warn("broker approvals unreadable", "err", err)
		return
	}
	b.mu.Lock()
	keys := make(map[string]proposal, len(b.proposals))
	for k, p := range b.proposals {
		keys[k] = p
	}
	b.mu.Unlock()
	for k, p := range keys {
		b.publishState(k, p, approvals)
	}
}

func keyOf(suffix string) string {
	parts := strings.Split(suffix, "/")
	if len(parts) != 3 || parts[0] != "actions" || parts[2] != "definition" {
		return ""
	}
	return parts[1]
}

// parseDefinition reads a definition payload. Fields of the server's
// definition that the protocol doesn't have (id, version) are dropped.
func parseDefinition(payload []byte) (action.Definition, error) {
	var def action.Definition
	if err := json.Unmarshal(payload, &def); err != nil {
		return action.Definition{}, fmt.Errorf("the definition is not valid JSON: %w", err)
	}
	def.ActionID, def.Version = 0, 0
	return def, nil
}

func (b *brokerActions) onDefinition(m link.Message) {
	key := keyOf(m.Suffix)
	if !action.ValidKey(key) {
		b.log.Warn("definition under an invalid key; ignored", "topic", m.Suffix)
		return
	}
	if len(m.Payload) == 0 {
		b.remove(key)
		return
	}
	var p proposal
	if len(m.Payload) > maxDefinitionBytes {
		p.err = fmt.Errorf("the definition is larger than %d KiB", maxDefinitionBytes>>10)
	} else if def, err := parseDefinition(m.Payload); err != nil {
		p.err = err
	} else {
		p.def, p.hash = def, action.KeyedHash(key, def)
		p.err = def.Validate()
	}
	b.mu.Lock()
	if _, known := b.proposals[key]; !known && len(b.proposals) >= maxBrokerActions {
		b.mu.Unlock()
		b.log.Warn("too many actions; definition ignored", "key", key, "max", maxBrokerActions)
		return
	}
	b.proposals[key] = p
	b.mu.Unlock()
	approvals, err := loadBrokerApprovals(b.dataDir)
	if err != nil {
		b.log.Warn("broker approvals unreadable", "err", err)
		approvals = map[string]string{}
	}
	b.publishState(key, p, approvals)
}

func (b *brokerActions) publishState(key string, p proposal, approvals map[string]string) {
	st := stateMsg{Hash: p.hash, Fingerprint: action.Fingerprint(p.hash)}
	switch {
	case p.err != nil:
		st.State, st.Error = stateInvalid, p.err.Error()
	case approvals[key] == p.hash:
		st.State = stateApproved
	default:
		st.State = statePending
	}
	body, _ := json.Marshal(st)
	if err := b.link.Publish("actions/"+key+"/state", true, body); err != nil {
		b.log.Warn("publish state", "key", key, "err", err)
	}
}

// remove forgets an action the controller took away: its approval, its
// state and its last run.
func (b *brokerActions) remove(key string) {
	b.mu.Lock()
	delete(b.proposals, key)
	b.mu.Unlock()
	if approvals, err := loadBrokerApprovals(b.dataDir); err == nil {
		if _, ok := approvals[key]; ok {
			delete(approvals, key)
			if err := saveBrokerApprovals(b.dataDir, approvals); err != nil {
				b.log.Warn("forget approval", "key", key, "err", err)
			}
		}
	}
	for _, suffix := range []string{"state", "last"} {
		if err := b.link.Publish("actions/"+key+"/"+suffix, true, nil); err != nil {
			b.log.Warn("clear "+suffix, "key", key, "err", err)
		}
	}
	b.log.Info("action removed by the controller", "key", key)
}

// firstTime records run_id and reports whether it is new.
func (b *brokerActions) firstTime(runID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.seen[runID] {
		return false
	}
	b.seen[runID] = true
	b.seenOrder = append(b.seenOrder, runID)
	if len(b.seenOrder) > rememberRunIDs {
		delete(b.seen, b.seenOrder[0])
		b.seenOrder = b.seenOrder[1:]
	}
	return true
}

// values turns the press's values (strings or numbers) into strings.
func values(raw map[string]json.RawMessage) (map[string]string, error) {
	out := make(map[string]string, len(raw))
	for name, v := range raw {
		var s string
		if err := json.Unmarshal(v, &s); err == nil {
			out[name] = s
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(v))
		dec.UseNumber()
		var n json.Number
		if err := dec.Decode(&n); err != nil {
			return nil, fmt.Errorf("%s: a value must be a string or a number", name)
		}
		out[name] = n.String()
	}
	return out, nil
}

func (b *brokerActions) publishRun(r runMsg) {
	body, _ := json.Marshal(r)
	if err := b.link.Publish("runs/"+r.RunID, false, body); err != nil {
		b.log.Warn("publish run", "run_id", r.RunID, "err", err)
	}
	if r.Status != "running" && r.Key != "" {
		if err := b.link.Publish("actions/"+r.Key+"/last", true, body); err != nil {
			b.log.Warn("publish last run", "key", r.Key, "err", err)
		}
	}
}

func (b *brokerActions) onPress(m link.Message) {
	if len(m.Payload) > maxPressBytes {
		b.log.Warn("press too large; ignored", "bytes", len(m.Payload))
		return
	}
	var pr press
	if err := json.Unmarshal(m.Payload, &pr); err != nil || !action.ValidRunID(pr.RunID) {
		b.log.Warn("press unreadable; ignored")
		return
	}
	if !b.firstTime(pr.RunID) {
		b.log.Info("press delivered twice; ignored", "run_id", pr.RunID)
		return
	}
	log := b.log.With("run_id", pr.RunID, "key", pr.Key)
	b.mu.Lock()
	p, known := b.proposals[pr.Key]
	b.mu.Unlock()
	name := p.def.Name
	if name == "" {
		name = pr.Key
	}
	key := pr.Key
	if !action.ValidKey(key) {
		key = ""
	}
	refuse := func(msg string) {
		log.Warn("press refused", "reason", msg)
		b.diag.AddRun(RunNote{At: b.now(), Name: name, OK: false, Text: "Refused by the PC: " + msg})
		b.publishRun(runMsg{RunID: pr.RunID, Key: key, Name: name, Status: "failed", Error: "Refused by the PC: " + msg,
			FinishedAt: b.now().UnixMilli()})
	}

	now := b.now()
	sent := time.UnixMilli(pr.SentAt)
	switch {
	case pr.SentAt <= 0:
		refuse("the press has no time")
		return
	case now.Sub(sent) > pressMaxAge:
		refuse(fmt.Sprintf("the press is %s old, more than %s (no late runs; are the clocks of the controller and this PC apart?)",
			now.Sub(sent).Round(time.Second), pressMaxAge))
		return
	case sent.Sub(now) > pressMaxAhead:
		refuse(fmt.Sprintf("the press is %s in the future (the clocks of the controller and this PC are apart)", sent.Sub(now).Round(time.Second)))
		return
	}
	if !known || key == "" {
		refuse("there is no action " + fmt.Sprintf("%q", pr.Key) + " on this PC")
		return
	}
	if p.err != nil {
		refuse("the definition is invalid: " + p.err.Error())
		return
	}
	approvals, err := loadBrokerApprovals(b.dataDir)
	if err != nil {
		refuse("its approvals can't be read (" + err.Error() + ")")
		return
	}
	if approvals[key] != p.hash {
		refuse("this version of the action was not approved here (fingerprint " + action.Fingerprint(p.hash) + ")")
		return
	}
	if pr.Hash != p.hash {
		refuse("the press is for another version of the action than the one approved here")
		return
	}
	given, err := values(pr.Params)
	if err != nil {
		refuse(err.Error())
		return
	}
	vals, err := checkValues(p.def, given)
	if err != nil {
		refuse(err.Error())
		return
	}
	select {
	case b.sem <- struct{}{}:
	default:
		refuse("too many runs at once")
		return
	}
	b.runs.Add(1)
	go func() {
		defer b.runs.Done()
		defer func() { <-b.sem }()
		b.execute(log, pr.RunID, key, p.def, vals)
	}()
}

func (b *brokerActions) execute(log *slog.Logger, runID, key string, def action.Definition, vals map[string]string) {
	started := b.now()
	base := runMsg{RunID: runID, Key: key, Name: def.Name, StartedAt: started.UnixMilli()}
	finish := func(res Result) {
		r := base
		r.Status, r.ExitCode, r.Output, r.Error = "failed", res.ExitCode, res.Output, res.Err
		if res.OK {
			r.Status = "ok"
		}
		if len(res.Image) > 0 {
			if err := b.link.Publish("runs/"+runID+"/image", false, res.Image); err != nil {
				log.Warn("publish image", "err", err)
			} else {
				r.Image = true
			}
		}
		r.FinishedAt = b.now().UnixMilli()
		b.publishRun(r)
	}
	note := func(res Result) {
		text := res.Err
		if res.OK {
			text = res.Output
		}
		b.diag.AddRun(RunNote{At: b.now(), Name: def.Name, OK: res.OK, Text: text})
	}
	pl, err := b.exec.Plan(def, vals)
	if err != nil {
		log.Warn("run cannot be planned", "err", err)
		note(Result{Err: err.Error()})
		finish(Result{Err: err.Error()})
		return
	}
	running := base
	running.Status = "running"
	b.publishRun(running)
	log.Info("run started", "kind", def.Kind)
	if pl.ReportFirst {
		finish(Result{OK: true, Output: "Sent to the computer."})
		res := b.exec.Execute(b.runCtx, pl)
		log.Info("run done", "ok", res.OK)
		note(res)
		return
	}
	ctx, cancel := context.WithTimeout(b.runCtx, time.Duration(def.TimeoutSeconds)*time.Second)
	defer cancel()
	res := b.exec.Execute(ctx, pl)
	log.Info("run done", "ok", res.OK)
	note(res)
	finish(res)
}

// --- approvals of broker actions: key -> hash, on the PC only ---

func loadBrokerApprovals(dataDir string) (map[string]string, error) {
	b, err := os.ReadFile(filepath.Join(dataDir, brokerApprovalsFile))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	var f approvalsFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("broker approvals file is damaged: %w", err)
	}
	if f.Approvals == nil {
		f.Approvals = map[string]string{}
	}
	return f.Approvals, nil
}

func saveBrokerApprovals(dataDir string, m map[string]string) error {
	b, err := json.MarshalIndent(approvalsFile{Approvals: m}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(dataDir, brokerApprovalsFile+".tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dataDir, brokerApprovalsFile))
}
