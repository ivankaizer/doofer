package agent

// Tray is what the tray icon shows and what its menu does. The platform
// draws it (RunTray); cmdRun feeds it status and handles the actions that
// need the agent itself.
type Tray struct {
	Version      string
	ComputerName string
	// Status carries the latest state; only the newest value matters.
	Status <-chan TrayStatus
	// CanUpdate is false when this build has no update source.
	CanUpdate bool
	// Update checks for a new version and offers to install it. It runs
	// on its own goroutine, so it may block on dialogs.
	Update func()
	// Quit stops the agent until the next sign-in.
	Quit func()
	// NoTray is called when the icon did not appear: Windows refused it,
	// typically at sign-in before the taskbar is ready.
	NoTray func()

	// LogPath is the agent's log, opened by "Open log".
	LogPath string
	// DataDir is where "Diagnostics…" saves its report before opening it.
	DataDir string
	// Diagnostics returns the same report as the Diagnostics action.
	Diagnostics func() string
	// Detailed is whether the detailed (debug) log is on at start;
	// SetDetailed turns it on or off until the agent restarts.
	Detailed    bool
	SetDetailed func(on bool)
}

// trayRuns is how many recent runs the tray menu lists.
const trayRuns = 5

// TrayStatus is one state of the agent as the tray shows it.
type TrayStatus struct {
	Connected bool
	// UpdateReady is set once a newer build was found.
	UpdateReady bool
	// Runs are the latest runs as menu titles, newest first.
	Runs []string
}

// latest is a one-slot channel where a new value replaces an unread one,
// so a slow reader always sees the current state and senders never block.
type latest[T any] struct{ ch chan T }

func newLatest[T any]() latest[T] { return latest[T]{ch: make(chan T, 1)} }

func (l latest[T]) set(v T) {
	for {
		select {
		case l.ch <- v:
			return
		default:
			select {
			case <-l.ch:
			default:
			}
		}
	}
}
