package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ivankaizer/doofer/internal/agent/link"
)

const appTitle = "Doofer"

// Options are build-time settings passed in from main.
type Options struct {
	Version string
	// LogLevel defaults to Info.
	LogLevel slog.Level
	// UpdateURL is the release folder updates come from (see Updater).
	// Empty turns updates off.
	UpdateURL string
	// Stdin is where link reads the broker password (os.Stdin by default).
	Stdin io.Reader
	// Resolve overrides the broker name lookup (tests).
	Resolve link.Resolver
}

const usageText = `Doofer agent

  doofer-agent link --broker URL --user NAME [--name NAME] [--ca FILE]
                                          link this PC to an MQTT broker; the password is read from stdin
  doofer-agent unlink                      forget the broker and remove this PC from it
  doofer-agent approve                     review and approve actions proposed for this PC
  doofer-agent run                         run in the background, with a tray icon (started at sign-in)
  doofer-agent stop                        stop the running agent
  doofer-agent uninstall                   unlink and remove the agent from this PC
  doofer-agent version`

// Main runs one agent command and returns the process exit code.
func Main(args []string, p Platform, opts Options) int {
	cmd := "run"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "run":
		return cmdRun(p, opts)
	case "link":
		return cmdLink(args, p, opts)
	case "unlink":
		return cmdUnlink(p, opts)
	case "stop":
		if err := p.StopRunning(15 * time.Second); err != nil {
			p.Notify(appTitle, "Stop failed: "+err.Error(), true)
			return 1
		}
		return 0
	case "uninstall":
		// Settings → Apps → Uninstall runs this.
		return cmdUninstall(p)
	case "approve":
		return cmdApprove(p, opts)
	case "version", "--version":
		p.Notify(appTitle, "Doofer agent "+opts.Version, false)
		return 0
	default:
		p.Notify(appTitle, usageText, cmd != "help" && cmd != "-h" && cmd != "--help")
		if cmd == "help" || cmd == "-h" || cmd == "--help" {
			return 0
		}
		return 2
	}
}

// NewTransport is the HTTP transport for updates: bounded dial, TLS and
// header waits so a dead network surfaces as an error instead of a hang.
func NewTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	t.TLSHandshakeTimeout = 10 * time.Second
	t.ResponseHeaderTimeout = 15 * time.Second
	return t
}

// openLog returns a logger writing to <dataDir>/agent.log (and stderr when
// asked).
func openLog(dataDir string, level slog.Leveler) (*slog.Logger, io.Closer, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, nil, err
	}
	f, err := openRotatingFile(filepath.Join(dataDir, "agent.log"), 1<<20)
	if err != nil {
		return nil, nil, err
	}
	return slog.New(slog.NewTextHandler(f, &slog.HandlerOptions{Level: level})), f, nil
}

// refuseElevated stops a command that was started with administrator
// rights. It first tries to start the same command again without them (so
// it also works on a PC where UAC is off and everything runs as
// administrator); only if that fails does it tell the user. stop reports
// whether the caller must return code instead of carrying on.
func refuseElevated(p Platform) (code int, stop bool) {
	err := p.CheckUnprivileged()
	switch {
	case err == nil:
		return 0, false
	case errors.Is(err, ErrElevated):
		if rerr := p.RelaunchUnprivileged(); rerr == nil {
			return 0, true
		} else if !errors.Is(rerr, ErrUnsupported) {
			p.Notify(appTitle, "Doofer must run as your normal user, not as administrator. "+
				"It could not drop the administrator rights by itself ("+rerr.Error()+"). "+
				"Run it again from a normal (not elevated) window.", true)
			return 1, true
		}
		p.Notify(appTitle, "Doofer must run as your normal user, not as administrator or root. "+
			"Run it again from a normal (not elevated) window.", true)
	default:
		p.Notify(appTitle, "Doofer can't start: "+err.Error(), true)
	}
	return 1, true
}

// exeName is how the user typed the agent's name, for usage hints.
func exeName() string {
	if len(os.Args) > 0 && os.Args[0] != "" {
		return filepath.Base(os.Args[0])
	}
	return "doofer-agent"
}

func sameFile(a, b string) bool {
	ai, err1 := os.Stat(a)
	bi, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(ai, bi)
}

// install copies the running binary to the platform's install path (unless
// it already runs from there) and returns that path.
func install(p Platform) (string, error) {
	dst, err := p.InstallPath()
	if err != nil {
		return "", err
	}
	src, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(src); err == nil {
		src = resolved
	}
	if si, err := os.Stat(src); err == nil {
		if di, err := os.Stat(dst); err == nil && os.SameFile(si, di) {
			return dst, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", err
	}
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return "", err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return dst, nil
}

func cmdRun(p Platform, opts Options) int {
	if code, stop := refuseElevated(p); stop {
		return code
	}
	release, err := p.SingleInstance()
	if errors.Is(err, ErrAlreadyRunning) {
		return 0 // started twice (e.g. sign-in plus a manual start): nothing to do
	}
	if err != nil {
		p.Notify(appTitle, "Doofer can't start: "+err.Error(), true)
		return 1
	}
	release = sync.OnceFunc(release) // also released early to restart after an update
	defer release()

	dataDir, err := p.DataDir()
	if err != nil {
		p.Notify(appTitle, "Doofer can't start: "+err.Error(), true)
		return 1
	}
	// The tray can turn on a detailed log until the agent restarts.
	level := new(slog.LevelVar)
	level.Set(opts.LogLevel)
	log, closer, err := openLog(dataDir, level)
	if err != nil {
		p.Notify(appTitle, "Doofer can't write its log: "+err.Error(), true)
		return 1
	}
	defer closer.Close()
	// Libraries that use the standard log package (the tray's does, for
	// its errors) write to agent.log too, not to a console nobody sees.
	slog.SetDefault(log)

	lcfg, lset, err := loadLinkConfig(dataDir, p)
	if errors.Is(err, ErrNotLinked) {
		log.Warn("not linked")
		p.Notify(appTitle, notLinkedText(), true)
		return 1
	}
	if err != nil {
		log.Error("load broker settings", "err", err)
		p.Notify(appTitle, "Doofer can't read its broker settings ("+err.Error()+"). Run link again.", true)
		return 1
	}

	stop, releaseStop, err := p.StopSignal()
	if err != nil {
		log.Error("stop signal", "err", err)
		return 1
	}
	releaseStop = sync.OnceFunc(releaseStop)
	defer releaseStop()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	go func() {
		select {
		case <-stop:
			log.Info("asked to stop")
			cancel()
		case <-ctx.Done():
		}
	}()

	exe, _ := os.Executable()
	if exe != "" {
		CleanupOld(exe)
		// Keeps the Apps entry's version current after an update.
		if installed, err := p.InstallPath(); err == nil && sameFile(exe, installed) {
			if err := p.RegisterApp(installed, opts.Version); err != nil {
				log.Warn("register the app", "err", err)
			}
		}
	}

	log.Info("starting", "version", opts.Version, "broker", lcfg.Broker, "id", lcfg.ID)
	logPath := filepath.Join(dataDir, "agent.log")
	diag := NewDiag(opts.Version, logPath, time.Now())
	diag.Broker, diag.BrokerUser, diag.ComputerID = lcfg.Broker, lcfg.User, lcfg.ID
	status := newLatest[TrayStatus]()
	var connected, updateReady atomic.Bool
	publish := func() {
		st := TrayStatus{Connected: connected.Load(), UpdateReady: updateReady.Load()}
		for _, r := range diag.Runs(trayRuns) {
			st.Runs = append(st.Runs, r.Title())
		}
		status.set(st)
	}
	diag.OnChange = publish
	publish()
	// restart is set once an update is in place: the new binary starts as
	// soon as this one has let go of the instance lock.
	var restart atomic.Bool
	// trayRestart is set when Windows did not take the tray icon: a new
	// process tries again (the tray library can't).
	var trayRestart atomic.Bool
	trayAttempt := trayAttempts()
	tray := Tray{
		Version:      opts.Version,
		ComputerName: lcfg.Name,
		Status:       status.ch,
		LogPath:      logPath,
		Diagnostics: func() string {
			return diag.Report(time.Now(), platformDiagnostics())
		},
		DataDir:  dataDir,
		Detailed: level.Level() <= slog.LevelDebug,
		SetDetailed: func(on bool) {
			if on {
				level.Set(slog.LevelDebug)
			} else {
				level.Set(opts.LogLevel)
			}
			log.Info("detailed log", "on", on)
		},
		NoTray: func() {
			if trayAttempt >= maxTrayAttempts {
				log.Error("no tray icon: Windows did not take it; Doofer keeps running without one", "attempts", trayAttempt)
				return
			}
			log.Error("no tray icon: Windows did not take it; restarting Doofer to try again", "attempt", trayAttempt)
			trayRestart.Store(true)
			cancel()
		},
		Quit: func() {
			log.Info("quit from the tray")
			cancel()
		},
	}
	if opts.UpdateURL != "" && exe != "" {
		up := &Updater{
			BaseURL: opts.UpdateURL,
			Exe:     exe,
			Client:  &http.Client{Transport: NewTransport(), Timeout: 5 * time.Minute},
		}
		var updating sync.Mutex
		tray.CanUpdate = true
		tray.Update = func() {
			if !updating.TryLock() {
				return
			}
			defer updating.Unlock()
			if installUpdate(ctx, p, log, up) {
				restart.Store(true)
				cancel()
			}
		}
		go watchUpdates(ctx, log, up, func() { updateReady.Store(true); publish() })
	}

	lk := &link.Link{
		Settings: lset,
		Info: link.Info{Name: lcfg.Name, Hostname: p.Hostname(), Platform: p.Name(), Arch: runtime.GOARCH,
			Version: opts.Version, Features: []string{}},
		Log:     log,
		Resolve: opts.Resolve,
		OnState: func(c bool, err error) {
			connected.Store(c)
			diag.BrokerState(time.Now(), c, err)
		},
	}
	actions := newBrokerActions(ctx, lk, dataDir, &Executor{DataDir: dataDir, Log: log, Diag: diag}, log, diag)

	done := make(chan struct{})
	go func() {
		defer close(done)
		served := make(chan struct{})
		go func() { defer close(served); actions.run(ctx) }()
		lk.Run(ctx)
		<-served
	}()
	p.RunTray(ctx, tray)
	if ctx.Err() == nil {
		log.Warn("the tray closed by itself; stopping")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(stopWithin):
		// Something did not let go (a run, the connection). Leave anyway: a
		// process that holds the instance lock but does nothing blocks
		// linking and restarts.
		log.Error("the agent did not stop in time; exiting anyway", "waited", stopWithin)
		return 1
	}
	if trayRestart.Load() && exe != "" {
		releaseStop()
		release()
		os.Setenv(trayAttemptEnv, strconv.Itoa(trayAttempt+1))
		time.Sleep(trayRetryPause)
		if err := p.StartDetached(exe, []string{"run"}); err != nil {
			log.Error("restart for the tray icon", "err", err)
			return 1
		}
		log.Info("restarting to add the tray icon")
		return 0
	}
	if restart.Load() {
		releaseStop()
		release()
		os.Unsetenv(trayAttemptEnv)
		if err := p.StartDetached(exe, []string{"run"}); err != nil {
			log.Error("start the updated agent", "err", err)
			p.Notify(appTitle, "Doofer was updated but could not restart: "+err.Error()+"\n\nSign out and in again to start it.", true)
			return 1
		}
		log.Info("restarting after update")
		return 0
	}
	log.Info("stopped")
	return 0
}

const (
	// stopWithin bounds how long the agent waits for its connection and
	// runs to end when it stops.
	stopWithin = 10 * time.Second

	// A process whose tray icon Windows did not take restarts itself to
	// try again, at most maxTrayAttempts times in a row; trayAttemptEnv
	// carries the count to the next process.
	maxTrayAttempts = 3
	trayAttemptEnv  = "DOOFER_TRAY_ATTEMPT"
)

// trayRetryPause gives the taskbar time before the next attempt (tests set
// it to 0).
var trayRetryPause = 5 * time.Second

// trayAttempts is how many processes in a row already failed to add the
// tray icon (0 normally).
func trayAttempts() int {
	n, _ := strconv.Atoi(os.Getenv(trayAttemptEnv))
	return max(n, 0)
}

// updateCheckEvery is how often the agent looks for a new build.
const updateCheckEvery = 6 * time.Hour

// watchUpdates checks for a new build shortly after start and then
// periodically, and calls found once one is published.
func watchUpdates(ctx context.Context, log *slog.Logger, up *Updater, found func()) {
	wait := time.Minute
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = updateCheckEvery
		_, err := up.Check(ctx)
		switch {
		case errors.Is(err, ErrUpToDate):
		case err != nil:
			log.Warn("update check failed", "err", err)
		default:
			log.Info("update available")
			found()
			return
		}
	}
}

// installUpdate checks for a new build, asks, and installs it. It reports
// whether the agent should restart.
func installUpdate(ctx context.Context, p Platform, log *slog.Logger, up *Updater) bool {
	sum, err := up.Check(ctx)
	if errors.Is(err, ErrUpToDate) {
		p.Notify(appTitle, "Doofer is up to date.", false)
		return false
	}
	if err != nil {
		log.Warn("update check failed", "err", err)
		p.Notify(appTitle, "Can't check for updates: "+err.Error(), true)
		return false
	}
	if !p.Confirm(appTitle, "A new version of Doofer is available. Install it now?\n\n"+
		"Doofer restarts; actions running right now are stopped.") {
		return false
	}
	if err := up.Install(ctx, sum); err != nil {
		log.Error("update failed", "err", err)
		p.Notify(appTitle, "Update failed: "+err.Error(), true)
		return false
	}
	log.Info("update installed")
	return true
}

// cmdUninstall removes Doofer from this PC: stops the agent, turns off start
// at sign-in, forgets the pairing and approvals, and removes the Apps entry,
// the Start menu shortcut and the installed files.
func cmdUninstall(p Platform) int {
	var errs []error
	if err := p.StopRunning(15 * time.Second); err != nil {
		errs = append(errs, err)
	}
	if err := p.DisableAutostart(); err != nil {
		errs = append(errs, err)
	}
	if dataDir, err := p.DataDir(); err != nil {
		errs = append(errs, err)
	} else {
		forgetOnBroker(p, dataDir, nil)
		if err := os.RemoveAll(dataDir); err != nil {
			errs = append(errs, err)
		}
	}
	if err := p.UnregisterApp(); err != nil {
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		p.Notify(appTitle, "Doofer was only partly removed: "+err.Error(), true)
		return 1
	}
	p.Notify(appTitle, "Doofer was removed from this PC, and the PC from the broker.", false)
	return 0
}

// notLinkedText says how to link the PC.
func notLinkedText() string {
	return "This PC is not linked to a broker yet. In PowerShell:\n\n" +
		"$p = Read-Host \"Broker password\" -AsSecureString\n" +
		"[Net.NetworkCredential]::new(\"\", $p).Password | " + exeName() + " link --broker mqtt://homeassistant.local:1883 --user NAME"
}

// cmdApprove shows each action proposed for this PC whose current version is
// not approved here, exactly as it will run, and records the ones the person
// at the PC approves. Approvals live on the PC only.
func cmdApprove(p Platform, opts Options) int {
	if code, stop := refuseElevated(p); stop {
		return code
	}
	dataDir, err := p.DataDir()
	if err != nil {
		p.Notify(appTitle, "Approve failed: "+err.Error(), true)
		return 1
	}
	lcfg, lset, err := loadLinkConfig(dataDir, p)
	if errors.Is(err, ErrNotLinked) {
		p.Notify(appTitle, notLinkedText(), true)
		return 1
	}
	if err != nil {
		p.Notify(appTitle, "Approve failed: "+err.Error(), true)
		return 1
	}
	log, closer, err := openLog(dataDir, opts.LogLevel)
	if err != nil {
		p.Notify(appTitle, "Approve failed: "+err.Error(), true)
		return 1
	}
	defer closer.Close()

	approved, skipped, invalid, err := approveBroker(p, log, dataDir, lcfg, lset, opts.Resolve)
	if err != nil {
		log.Warn("approve over the broker", "err", err)
		p.Notify(appTitle, "Approve failed: can't read the actions from the broker: "+err.Error(), true)
		return 1
	}
	msg := fmt.Sprintf("%d approved, %d skipped.", approved, skipped)
	if approved+skipped == 0 {
		msg = "No actions are waiting for approval on this PC."
	}
	if invalid > 0 {
		msg += fmt.Sprintf(" %d invalid action(s) were not offered; see the log.", invalid)
	}
	p.Notify(appTitle, msg, false)
	return 0
}
