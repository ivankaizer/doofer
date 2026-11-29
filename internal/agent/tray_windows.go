//go:build windows

package agent

import (
	"context"
	_ "embed"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"fyne.io/systray"
)

var (
	//go:embed icons/tray-online.ico
	iconOnline []byte
	//go:embed icons/tray-offline.ico
	iconOffline []byte
)

// RunTray shows the Doofer icon in the notification area. systray locks the
// main goroutine to its OS thread at init, and its message loop must run
// there, so cmdRun calls this from main.
//
// The tray library adds the icon once. If Windows refuses it (at sign-in,
// before the taskbar is ready), the library gives up quietly: no icon, no
// menu, while the agent keeps running. So RunTray first waits for the
// taskbar, and calls t.NoTray if the icon is still not there after
// trayReadyWithin.
func (windowsPlatform) RunTray(ctx context.Context, t Tray) {
	if !waitForTaskbar(ctx, taskbarWait) {
		return // stopping
	}
	ready := make(chan struct{})
	go func() {
		select {
		case <-ready:
		case <-ctx.Done():
		case <-time.After(trayReadyWithin):
			if t.NoTray != nil {
				t.NoTray()
			}
		}
		<-ctx.Done()
		systray.Quit()
	}()
	systray.Run(func() {
		close(ready)
		trayMenu(ctx, t)
	}, nil)
}

const (
	taskbarWait     = 2 * time.Minute
	trayReadyWithin = 20 * time.Second
)

var procFindWindow = user32.NewProc("FindWindowW")

// waitForTaskbar waits until the taskbar window exists, and a moment more
// if it had to wait (the notification area comes up after the taskbar). It
// gives up after max and tries anyway. It returns false if ctx ended.
func waitForTaskbar(ctx context.Context, max time.Duration) bool {
	class := utf16("Shell_TrayWnd")
	deadline := time.Now().Add(max)
	waited := false
	for {
		if h, _, _ := procFindWindow.Call(uintptr(unsafe.Pointer(class)), 0); h != 0 {
			break
		}
		if time.Now().After(deadline) {
			slog.Warn("no taskbar yet; adding the tray icon anyway")
			return ctx.Err() == nil
		}
		waited = true
		select {
		case <-ctx.Done():
			return false
		case <-time.After(500 * time.Millisecond):
		}
	}
	if waited {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(3 * time.Second):
		}
	}
	return true
}

func trayMenu(ctx context.Context, t Tray) {
	name := "Doofer"
	if t.ComputerName != "" {
		name = "Doofer · " + t.ComputerName
	}
	systray.SetIcon(iconOffline)
	systray.SetTooltip(name + " · connecting…")

	state := systray.AddMenuItem("Connecting…", "")
	state.Disable()
	systray.AddSeparator()
	approve := systray.AddMenuItem("Approve actions…", "Review actions proposed for this PC")
	recent := systray.AddMenuItem("Recent runs", "What ran on this PC and how it ended")
	runs := make([]*systray.MenuItem, trayRuns)
	for i := range runs {
		runs[i] = recent.AddSubMenuItem("", "")
		runs[i].Disable()
		runs[i].Hide()
	}
	systray.AddSeparator()
	diagnostics := systray.AddMenuItem("Diagnostics…", "Connection, rights, the active app, recent runs and the end of the log, in Notepad")
	openLog := systray.AddMenuItem("Open log", "Open the agent's log in Notepad")
	detailed := systray.AddMenuItemCheckbox("Detailed log", "Log every run in detail until Doofer restarts", t.Detailed)
	systray.AddSeparator()
	update := systray.AddMenuItem("Check for updates", "")
	if !t.CanUpdate {
		update.Hide()
	}
	version := systray.AddMenuItem("Version "+t.Version, "")
	version.Disable()
	quit := systray.AddMenuItem("Quit Doofer", "Stop Doofer until you sign in again")

	showRuns := func(titles []string) {
		if len(titles) == 0 {
			titles = []string{"No runs since Doofer started"}
		}
		for i, item := range runs {
			if i < len(titles) {
				item.SetTitle(titles[i])
				item.Show()
			} else {
				item.Hide()
			}
		}
	}
	showRuns(nil)

	go func() {
		for {
			select {
			case <-ctx.Done():
				systray.Quit()
				return
			case st := <-t.Status:
				if st.Connected {
					systray.SetIcon(iconOnline)
					systray.SetTooltip(name + " · connected")
					state.SetTitle("Connected")
				} else {
					systray.SetIcon(iconOffline)
					systray.SetTooltip(name + " · not connected")
					state.SetTitle("Not connected · retrying")
				}
				if st.UpdateReady {
					update.SetTitle("Install update")
				}
				showRuns(st.Runs)
			case <-approve.ClickedCh:
				if exe, err := os.Executable(); err == nil {
					(windowsPlatform{}).StartDetached(exe, []string{"approve"})
				}
			case <-diagnostics.ClickedCh:
				if t.Diagnostics != nil {
					go showDiagnostics(t)
				}
			case <-openLog.ClickedCh:
				if t.LogPath != "" {
					openInNotepad(t.LogPath)
				}
			case <-detailed.ClickedCh:
				on := !detailed.Checked()
				if on {
					detailed.Check()
				} else {
					detailed.Uncheck()
				}
				if t.SetDetailed != nil {
					t.SetDetailed(on)
				}
			case <-update.ClickedCh:
				if t.Update != nil {
					go t.Update()
				}
			case <-quit.ClickedCh:
				if t.Quit != nil {
					t.Quit()
				}
			}
		}
	}()
}

// showDiagnostics saves the report next to the log and opens it in
// Notepad, where it can be read whole and copied into a message.
func showDiagnostics(t Tray) {
	report := t.Diagnostics()
	path := filepath.Join(t.DataDir, "diagnostics.txt")
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(report, "\n", "\r\n")), 0o600); err != nil {
		(windowsPlatform{}).Notify(appTitle, report, false)
		return
	}
	openInNotepad(path)
}

func openInNotepad(path string) {
	if err := shellOpen("notepad.exe", []string{path}); err != nil {
		(windowsPlatform{}).Notify(appTitle, "Can't open "+path+": "+err.Error(), true)
	}
}
