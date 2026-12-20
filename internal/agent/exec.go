package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ivankaizer/doofer/internal/action"
)

// Result is the outcome of one run, reported back to the server.
type Result struct {
	OK       bool
	ExitCode *int
	Output   string
	Err      string
	// Image is a JPEG the run returned (a screenshot), or nil.
	Image []byte
}

// plan is what an approved definition turns into on this platform. Exactly
// one of Argv, Func or Shot is set.
type plan struct {
	// Argv runs a program directly (never through a shell string). In it,
	// scriptPlaceholder stands for the path of Script written to a file.
	Argv      []string
	Script    string
	ScriptExt string
	// Detach starts Argv without waiting (opening an app).
	Detach bool
	// Then runs after a successful Argv; its output is appended (e.g. read
	// back the volume that was just set).
	Then []string
	// Func does the work in-process (info, key presses, Windows calls).
	Func func(ctx context.Context) (string, error)
	// Shot takes a screenshot in-process: a line of text and a JPEG.
	Shot func(ctx context.Context) (string, []byte, error)
	// ReportFirst reports success before acting (power: the PC may be gone
	// a moment later).
	ReportFirst bool
}

const scriptPlaceholder = "\x00script\x00"

// maxOutput is how much output the agent keeps (the tail).
const maxOutput = 16 << 10

// Executor turns definitions into plans and carries them out.
type Executor struct {
	DataDir string
	Log     *slog.Logger
	// Diag answers the Diagnostics action. Optional.
	Diag     *Diag
	LookPath func(string) (string, error) // default exec.LookPath
	Getenv   func(string) string          // default os.Getenv
	SysRoot  string                       // default "/" (Linux info reads /sys and /proc under it)

	// planFunc replaces the platform's planning in tests, so what the agent
	// does around a plan can be tried where actions don't run.
	planFunc func(action.Definition, map[string]string) (plan, error)
}

// Plan validates the run values and builds this platform's plan.
func (e *Executor) Plan(def action.Definition, values map[string]string) (plan, error) {
	if e.planFunc != nil {
		return e.planFunc(def, values)
	}
	if def.Kind == action.KindInfo && def.Mode == action.InfoDiagnostics {
		return plan{Func: func(context.Context) (string, error) {
			return e.Diag.Report(time.Now(), platformDiagnostics()), nil
		}}, nil
	}
	if def.Kind == action.KindWindows {
		return windowsPlan(values), nil
	}
	return e.platformPlan(def, values)
}

// Execute carries out a plan within ctx's deadline.
func (e *Executor) Execute(ctx context.Context, p plan) Result {
	if p.Shot != nil {
		out, img, err := p.Shot(ctx)
		if err != nil {
			return Result{Output: out, Err: err.Error()}
		}
		return Result{OK: true, Output: out, Image: img}
	}
	if p.Func != nil {
		out, err := p.Func(ctx)
		if err != nil {
			return Result{Output: out, Err: err.Error()}
		}
		return Result{OK: true, Output: out}
	}
	if len(p.Argv) == 0 {
		return Result{Err: "nothing to run"}
	}

	argv := append([]string(nil), p.Argv...)
	if p.Script != "" {
		path, cleanup, err := e.writeScript(p.Script, p.ScriptExt)
		if err != nil {
			return Result{Err: "could not write the script: " + err.Error()}
		}
		defer cleanup()
		for i, a := range argv {
			if a == scriptPlaceholder {
				argv[i] = path
			}
		}
	}

	if p.Detach {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir = homeDir()
		detach(cmd)
		if err := cmd.Start(); err != nil {
			return Result{Err: "could not start: " + err.Error()}
		}
		pid := cmd.Process.Pid
		cmd.Process.Release()
		return Result{OK: true, Output: fmt.Sprintf("Started %s (pid %d)", filepath.Base(argv[0]), pid)}
	}

	out := &tailBuffer{max: maxOutput}
	code, err := e.runCommand(ctx, argv, out)
	if err == nil && code == 0 && len(p.Then) > 0 {
		e.runCommand(ctx, p.Then, out)
	}
	res := Result{Output: out.String()}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		res.Err = "Stopped: it ran past its time limit."
		if code >= 0 {
			res.ExitCode = &code
		}
	case err != nil:
		res.Err = err.Error()
	case code != 0:
		res.ExitCode = &code
		res.Err = fmt.Sprintf("Exited with code %d.", code)
	default:
		res.OK, res.ExitCode = true, &code
	}
	return res
}

// runCommand runs argv, writing combined output to out. On timeout the whole
// process tree is killed. It returns the exit code (-1 if it never started).
func (e *Executor) runCommand(ctx context.Context, argv []string, out *tailBuffer) (int, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = homeDir()
	cmd.Stdout, cmd.Stderr = out, out
	killTree(cmd)
	// If a child keeps the pipes open after the timeout, stop waiting.
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if cmd.ProcessState == nil {
		return -1, fmt.Errorf("could not start %s: %w", filepath.Base(argv[0]), err)
	}
	return cmd.ProcessState.ExitCode(), nil
}

// writeScript writes the approved script body to a private temp file.
func (e *Executor) writeScript(body, ext string) (string, func(), error) {
	dir := filepath.Join(e.DataDir, "run")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	b := make([]byte, 8)
	rand.Read(b)
	path := filepath.Join(dir, "script-"+hex.EncodeToString(b)+ext)
	data := []byte(body)
	if ext == ".ps1" {
		// Windows PowerShell 5.1 reads BOM-less files as ANSI.
		data = append([]byte{0xEF, 0xBB, 0xBF}, data...)
	}
	if err := os.WriteFile(path, data, 0o700); err != nil {
		return "", nil, err
	}
	return path, func() { os.Remove(path) }, nil
}

func homeDir() string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return ""
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	mu        sync.Mutex
	max       int
	buf       []byte
	truncated bool
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
		t.truncated = true
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := strings.ToValidUTF8(string(t.buf), "")
	if t.truncated {
		return "…" + s
	}
	return s
}

func (e *Executor) lookPath(name string) (string, error) {
	if e.LookPath != nil {
		return e.LookPath(name)
	}
	return exec.LookPath(name)
}

// firstTool returns the first of names found on PATH.
func (e *Executor) firstTool(names ...string) (string, string, error) {
	for _, n := range names {
		if p, err := e.lookPath(n); err == nil {
			return n, p, nil
		}
	}
	return "", "", fmt.Errorf("none of %s is installed", strings.Join(names, ", "))
}
