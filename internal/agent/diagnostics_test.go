package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ivankaizer/doofer/internal/action"
)

func TestDiagReport(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "agent.log")
	var lines []string
	for i := 1; i <= 60; i++ {
		lines = append(lines, "line "+strconv.Itoa(i))
	}
	os.WriteFile(logPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600)

	start := time.Date(2026, 11, 11, 14, 0, 0, 0, time.UTC)
	d := NewDiag("v1", logPath, start)
	d.Broker, d.BrokerUser, d.ComputerID = "mqtt://homeassistant.local:1883", "gaming-pc", "3f9c0a7d1e2b4c58"
	changes := 0
	d.OnChange = func() { changes++ }
	d.BrokerState(start.Add(time.Minute), true, nil)
	d.BrokerState(start.Add(38*time.Minute), false, errors.New("connection lost: EOF"))
	d.BrokerState(start.Add(39*time.Minute), true, nil)
	d.AddRun(RunNote{At: start.Add(40 * time.Minute), Name: "Volume", OK: true, Text: "Volume set to 40%\nmore"})
	d.AddRun(RunNote{At: start.Add(41 * time.Minute), Name: "Fullscreen", Text: "Refused by the PC: not approved"})
	if changes != 5 {
		t.Errorf("OnChange called %d times, want 5", changes)
	}

	r := d.Report(start.Add(2*time.Hour+14*time.Minute), []string{"Active app: game.exe"})
	for _, want := range []string{
		"Doofer agent v1, running for 2h 14m",
		"Broker: mqtt://homeassistant.local:1883 as gaming-pc, computer id 3f9c0a7d1e2b4c58",
		"Broker connection: connected for 1h 35m",
		"Last broker error (1h 36m ago): connection lost: EOF",
		"Active app: game.exe",
		"14:41 ✗ Fullscreen: Refused by the PC: not approved\n  14:40 ✓ Volume: Volume set to 40% …",
		"  line 21\n", "  line 60",
	} {
		if !strings.Contains(r, want) {
			t.Errorf("report lacks %q:\n%s", want, r)
		}
	}
	if strings.Contains(r, "line 20\n") {
		t.Error("report has more than the last 40 log lines")
	}
}

func TestDiagKeepsTheLatestRuns(t *testing.T) {
	d := NewDiag("v1", "", time.Now())
	for i := 0; i < keepRunNotes+3; i++ {
		d.AddRun(RunNote{Name: strconv.Itoa(i), OK: true})
	}
	runs := d.Runs(100)
	if len(runs) != keepRunNotes || runs[0].Name != strconv.Itoa(keepRunNotes+2) {
		t.Fatalf("runs = %v", runs)
	}
	if got := d.Runs(2); len(got) != 2 {
		t.Fatalf("Runs(2) = %v", got)
	}
}

func TestNilDiagIsHarmless(t *testing.T) {
	var d *Diag
	d.BrokerState(time.Now(), false, errors.New("x"))
	d.AddRun(RunNote{})
	if d.Runs(5) != nil || d.Report(time.Now(), nil) == "" {
		t.Fatal("nil Diag misbehaves")
	}
}

func TestDiagnosticsActionReportsThroughTheExecutor(t *testing.T) {
	d := NewDiag("v9", "", time.Now())
	e := &Executor{DataDir: t.TempDir(), Diag: d}
	p, err := e.Plan(diagnosticsDef(), nil)
	if err != nil {
		t.Fatal(err)
	}
	res := e.Execute(t.Context(), p)
	if !res.OK || !strings.Contains(res.Output, "Doofer agent v9") {
		t.Fatalf("result %+v", res)
	}
}

func diagnosticsDef() action.Definition {
	return action.Definition{ActionID: 1, Version: 1, Name: "Diagnostics", Kind: action.KindInfo,
		Mode: action.InfoDiagnostics, TimeoutSeconds: 30}
}
