package agent

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// Diag is what the agent knows about itself, for the Diagnostics action and
// the tray: the broker connection, recent runs and where the log is. Every method
// is safe on a nil *Diag (it then does nothing), so tests and the pairing
// path need none.
type Diag struct {
	Version string
	LogPath string
	// OnChange is called after a run or a connection change, e.g. to
	// refresh the tray. It must not block.
	OnChange func()

	mu      sync.Mutex
	started time.Time
	runs    []RunNote // newest first

	// The broker link, when this PC is linked (Broker is its address).
	Broker      string
	BrokerUser  string
	ComputerID  string
	brokerUp    bool
	brokerSince time.Time
	brokerErr   string
	brokerErrAt time.Time
}

// BrokerState records the broker link connecting (err nil) or dropping.
func (d *Diag) BrokerState(now time.Time, connected bool, err error) {
	if d == nil {
		return
	}
	d.mu.Lock()
	if connected != d.brokerUp || d.brokerSince.IsZero() {
		d.brokerSince = now
	}
	d.brokerUp = connected
	if err != nil {
		d.brokerErr, d.brokerErrAt = err.Error(), now
	}
	d.mu.Unlock()
	d.changed()
}

// RunNote is one finished run as the tray and the report list it.
type RunNote struct {
	At   time.Time
	Name string
	OK   bool
	Text string // first line of the error or the output
}

const keepRunNotes = 10

// NewDiag starts the clock for uptime.
func NewDiag(version, logPath string, now time.Time) *Diag {
	return &Diag{Version: version, LogPath: logPath, started: now}
}

func (d *Diag) changed() {
	if d.OnChange != nil {
		d.OnChange()
	}
}

// AddRun records a finished run.
func (d *Diag) AddRun(n RunNote) {
	if d == nil {
		return
	}
	n.Text = firstLine(n.Text, 120)
	d.mu.Lock()
	d.runs = append([]RunNote{n}, d.runs...)
	if len(d.runs) > keepRunNotes {
		d.runs = d.runs[:keepRunNotes]
	}
	d.mu.Unlock()
	d.changed()
}

// Runs returns up to n recent runs, newest first.
func (d *Diag) Runs(n int) []RunNote {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]RunNote(nil), d.runs[:min(n, len(d.runs))]...)
}

// Title is how a run shows in a menu or a list: "14:37 ✓ Open YouTube: Opened …".
func (n RunNote) Title() string {
	mark := "✓"
	if !n.OK {
		mark = "✗"
	}
	s := n.At.Format("15:04") + " " + mark + " " + n.Name
	if n.Text != "" {
		s += ": " + n.Text
	}
	return s
}

// logTailLines is how much of the log the report includes.
const logTailLines = 40

// Report is the full text: the agent, the platform's own lines (rights,
// screen, active app), recent runs and the end of the log.
func (d *Diag) Report(now time.Time, platform []string) string {
	if d == nil {
		return "No diagnostics in this process."
	}
	d.mu.Lock()
	started := d.started
	brokerUp, brokerSince, brokerErr, brokerErrAt := d.brokerUp, d.brokerSince, d.brokerErr, d.brokerErrAt
	d.mu.Unlock()

	var b strings.Builder
	fmt.Fprintf(&b, "Doofer agent %s, running for %s\n", d.Version, round(now.Sub(started)))
	if d.Broker == "" {
		b.WriteString("Broker: not linked\n")
	} else {
		fmt.Fprintf(&b, "Broker: %s as %s, computer id %s\n", d.Broker, d.BrokerUser, d.ComputerID)
		if brokerSince.IsZero() {
			brokerSince = started
		}
		state := "connected"
		if !brokerUp {
			state = "NOT connected"
		}
		fmt.Fprintf(&b, "Broker connection: %s for %s\n", state, round(now.Sub(brokerSince)))
		if brokerErr != "" {
			fmt.Fprintf(&b, "Last broker error (%s ago): %s\n", round(now.Sub(brokerErrAt)), brokerErr)
		}
	}
	for _, l := range platform {
		b.WriteString(l + "\n")
	}

	b.WriteString("\nRecent runs on this PC:\n")
	runs := d.Runs(keepRunNotes)
	if len(runs) == 0 {
		b.WriteString("  none since the agent started\n")
	}
	for _, r := range runs {
		b.WriteString("  " + r.Title() + "\n")
	}

	if d.LogPath != "" {
		fmt.Fprintf(&b, "\nEnd of the log (%s):\n", d.LogPath)
		lines, err := tailLines(d.LogPath, logTailLines)
		if err != nil {
			fmt.Fprintf(&b, "  can't read it: %v\n", err)
		}
		for _, l := range lines {
			b.WriteString("  " + l + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// tailLines returns the last n lines of a file, reading at most its last
// 64 KB.
func tailLines(path string, n int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	const window = 64 << 10
	off := max(st.Size()-window, 0)
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"), "\n")
	if off > 0 && len(lines) > 0 {
		lines = lines[1:] // cut mid-line
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	if len(lines) == 1 && lines[0] == "" {
		return nil, nil
	}
	return lines, nil
}

func firstLine(s string, max int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i]) + " …"
	}
	if r := []rune(s); len(r) > max {
		s = string(r[:max-1]) + "…"
	}
	return s
}

// round writes a duration the way people say it: "45s", "12m", "2h 13m",
// "3d 4h".
func round(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh %dm", int(d/time.Hour), int(d%time.Hour/time.Minute))
	default:
		return fmt.Sprintf("%dd %dh", int(d/(24*time.Hour)), int(d%(24*time.Hour)/time.Hour))
	}
}
