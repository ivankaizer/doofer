package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ivankaizer/doofer/internal/action"
)

// needsExecutor skips tests that really run scripts: actions run on
// Windows (CI runs these tests there, with Git Bash for sh and bash) and
// Linux.
func needsExecutor(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("actions run only on Windows and Linux")
	}
}

func defJSON(t *testing.T, d action.Definition) string {
	t.Helper()
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func echoScript() action.Definition {
	return action.Definition{
		Name: "Echo", Kind: action.KindScript, Shell: "sh",
		Script:         "printf '[%s]\\n' \"$@\"\necho done\n",
		Args:           []string{"fixed arg", "{who}"},
		Params:         []action.Param{{Name: "who", Type: action.ParamEnum, Options: []string{"a b; rm -rf ~", "plain"}}},
		TimeoutSeconds: 10,
	}
}

func TestApprovedScriptRunsWithArgumentsKeptWhole(t *testing.T) {
	needsExecutor(t)
	c := newControllerWith(t, &Executor{})
	hash := c.approved("echo", defJSON(t, echoScript()))
	r := c.result(c.press("echo", hash, `{"who":"a b; rm -rf ~"}`, time.Now()))
	if r.Status != "ok" {
		t.Fatalf("run %+v", r)
	}
	if want := "[fixed arg]\n[a b; rm -rf ~]\ndone\n"; r.Output != want {
		t.Fatalf("output %q, want %q", r.Output, want)
	}
	if r.ExitCode == nil || *r.ExitCode != 0 {
		t.Fatalf("exit code %v", r.ExitCode)
	}
	if left, _ := filepath.Glob(filepath.Join(c.dataDir, "run", "*")); len(left) != 0 {
		t.Fatalf("script files left behind: %v", left)
	}
	// A value outside the approved schema runs nothing.
	if r := c.result(c.press("echo", hash, `{"who":"evil"}`, time.Now())); r.Status != "failed" || !strings.Contains(r.Error, "Refused by the PC") {
		t.Fatalf("value outside the schema: %+v", r)
	}
}

func TestStalePressIsNeverExecuted(t *testing.T) {
	needsExecutor(t)
	c := newControllerWith(t, &Executor{})
	marker := filepath.Join(t.TempDir(), "ran")
	d := action.Definition{Name: "Touch", Kind: action.KindScript, Shell: "sh",
		Script: "touch \"$1\"\n", Args: []string{marker}, TimeoutSeconds: 5}
	hash := c.approved("touch", defJSON(t, d))
	if r := c.result(c.press("touch", hash, "", time.Now().Add(-time.Minute))); r.Status != "failed" {
		t.Fatalf("stale press: %+v", r)
	}
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a stale press was executed")
	}
}

func TestScriptTimeoutKillsTheWholeTree(t *testing.T) {
	needsExecutor(t)
	c := newControllerWith(t, &Executor{})
	d := action.Definition{Name: "Hang", Kind: action.KindScript, Shell: "sh",
		Script: "echo before\nsleep 30 &\nsleep 30\n", TimeoutSeconds: 1}
	hash := c.approved("hang", defJSON(t, d))
	start := time.Now()
	r := c.result(c.press("hang", hash, "", time.Now()))
	if r.Status != "failed" || !strings.Contains(r.Error, "time limit") || !strings.Contains(r.Output, "before") {
		t.Fatalf("run %+v", r)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("timeout took %s", took)
	}
}

func TestFailingScriptReportsExitCodeAndOutput(t *testing.T) {
	needsExecutor(t)
	c := newControllerWith(t, &Executor{})
	d := action.Definition{Name: "Fail", Kind: action.KindScript, Shell: "bash",
		Script: "echo to-stdout\necho to-stderr >&2\nexit 3\n", TimeoutSeconds: 5}
	hash := c.approved("fail", defJSON(t, d))
	r := c.result(c.press("fail", hash, "", time.Now()))
	if r.Status != "failed" || r.ExitCode == nil || *r.ExitCode != 3 {
		t.Fatalf("run %+v", r)
	}
	if !strings.Contains(r.Output, "to-stdout") || !strings.Contains(r.Output, "to-stderr") {
		t.Fatalf("output %q", r.Output)
	}
}

func TestOutputKeepsOnlyTheTail(t *testing.T) {
	tb := &tailBuffer{max: 10}
	tb.Write([]byte("0123456789abcdef"))
	if got := tb.String(); got != "…6789abcdef" {
		t.Fatalf("tail = %q", got)
	}
}
