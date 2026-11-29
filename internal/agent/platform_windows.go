//go:build windows

package agent

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	runKeyPath    = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValueName  = "DooferAgent"
	mutexName     = `Local\DooferAgent`
	stopEventName = `Local\DooferAgentStop`
)

// dpapiEntropy binds protected blobs to this program: another program running
// as the same user cannot decrypt them with a plain CryptUnprotectData call.
var dpapiEntropy = []byte("doofer secret v1")

type windowsPlatform struct{}

// NewPlatform returns the Windows platform.
func NewPlatform() Platform { return windowsPlatform{} }

func (windowsPlatform) Name() string { return "windows" }

func (windowsPlatform) Hostname() string {
	h, _ := os.Hostname()
	return h
}

// localAppData is %LOCALAPPDATA%: per user and per machine. Unlike
// %APPDATA% it never roams, so the credential cannot follow a roaming profile
// to another PC.
func localAppData() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("find %%LOCALAPPDATA%%: %w", err)
	}
	return dir, nil
}

func (windowsPlatform) DataDir() (string, error) {
	base, err := localAppData()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "Doofer"), nil
}

func (windowsPlatform) InstallPath() (string, error) {
	base, err := localAppData()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "Programs", "Doofer", "doofer-agent.exe"), nil
}

func blobBytes(b windows.DataBlob) []byte {
	if b.Data == nil || b.Size == 0 {
		return nil
	}
	return append([]byte(nil), unsafe.Slice(b.Data, b.Size)...)
}

// Protect encrypts with DPAPI in the current-user scope.
func (windowsPlatform) Protect(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, errors.New("protect: nothing to protect")
	}
	in := windows.DataBlob{Size: uint32(len(plain)), Data: &plain[0]}
	entropy := windows.DataBlob{Size: uint32(len(dpapiEntropy)), Data: &dpapiEntropy[0]}
	var out windows.DataBlob
	if err := windows.CryptProtectData(&in, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, fmt.Errorf("protect: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return blobBytes(out), nil
}

func (windowsPlatform) Unprotect(blob []byte) ([]byte, error) {
	if len(blob) == 0 {
		return nil, errors.New("unprotect: empty credential")
	}
	in := windows.DataBlob{Size: uint32(len(blob)), Data: &blob[0]}
	entropy := windows.DataBlob{Size: uint32(len(dpapiEntropy)), Data: &dpapiEntropy[0]}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&in, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, fmt.Errorf("unprotect: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return blobBytes(out), nil
}

// CheckUnprivileged refuses a token in which the Administrators group is
// enabled, and the SYSTEM account. It does not use the token's "elevated"
// flag: with UAC turned off every process of an administrator has it, even
// one started with a reduced token (runas /trustlevel:0x20000), whose
// Administrators group is deny-only.
func (windowsPlatform) CheckUnprivileged() error {
	tok := windows.GetCurrentProcessToken()
	u, err := tok.GetTokenUser()
	if err != nil {
		return fmt.Errorf("read process token: %w", err)
	}
	if u.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
		return ErrElevated
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return fmt.Errorf("administrators group: %w", err)
	}
	// Token 0: CheckTokenMembership uses the calling thread's effective
	// token, and counts only enabled groups (not deny-only ones).
	isAdmin, err := windows.Token(0).IsMember(admins)
	if err != nil {
		return fmt.Errorf("check administrators group: %w", err)
	}
	if isAdmin {
		return ErrElevated
	}
	return nil
}

var (
	advapi32                       = windows.NewLazySystemDLL("advapi32.dll")
	procSaferCreateLevel           = advapi32.NewProc("SaferCreateLevel")
	procSaferComputeTokenFromLevel = advapi32.NewProc("SaferComputeTokenFromLevel")
	procSaferCloseLevel            = advapi32.NewProc("SaferCloseLevel")
)

const (
	saferScopeUser       = 2       // SAFER_SCOPEID_USER
	saferLevelNormalUser = 0x20000 // SAFER_LEVELID_NORMALUSER, as runas /trustlevel:0x20000
	saferLevelOpenSave   = 1       // SAFER_LEVEL_OPEN

	// relaunchedEnv marks the relaunched process, so it never relaunches
	// again (no loop if the reduced token still counted as administrator).
	relaunchedEnv = "DOOFER_AGENT_RELAUNCHED"
)

// RelaunchUnprivileged starts this program again with the same arguments
// under a "normal user" token: the same user, the Administrators group
// deny-only, administrator privileges removed, medium integrity. This is
// what runas /trustlevel:0x20000 does. It returns once the new process has
// started; the caller then exits.
func (windowsPlatform) RelaunchUnprivileged() error {
	if os.Getenv(relaunchedEnv) != "" {
		return errors.New("the reduced token still has administrator rights")
	}
	var level windows.Handle
	if r, _, e := procSaferCreateLevel.Call(saferScopeUser, saferLevelNormalUser, saferLevelOpenSave,
		uintptr(unsafe.Pointer(&level)), 0); r == 0 {
		return fmt.Errorf("SaferCreateLevel: %w", e)
	}
	defer procSaferCloseLevel.Call(uintptr(level))
	var tok windows.Token
	if r, _, e := procSaferComputeTokenFromLevel.Call(uintptr(level), 0,
		uintptr(unsafe.Pointer(&tok)), 0, 0); r == 0 {
		return fmt.Errorf("SaferComputeTokenFromLevel: %w", e)
	}
	defer tok.Close()

	// Run at the integrity level of the user's desktop: medium normally.
	// With UAC off the desktop (Explorer) and every app run at high
	// integrity, and Windows keeps a medium process from talking to their
	// windows: no tray icon ("Access is denied") and key presses silently
	// dropped. The administrator group and privileges are gone either way;
	// matching the desktop opens no boundary that exists on such a PC.
	// Lowering is always allowed; raising is not, so this never goes above
	// the reduced token's own level.
	var labelSid windows.WELL_KNOWN_SID_TYPE = windows.WinMediumLabelSid
	if shellIntegrity() >= 0x3000 {
		labelSid = windows.WinHighLabelSid
	}
	if sid, err := windows.CreateWellKnownSid(labelSid); err == nil {
		label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: sid, Attributes: windows.SE_GROUP_INTEGRITY}}
		_ = windows.SetTokenInformation(tok, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&label)), label.Size())
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmdLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{exe}, os.Args[1:]...)))
	if err != nil {
		return err
	}
	appName, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	// The child inherits this process's environment (env = nil).
	if err := os.Setenv(relaunchedEnv, "1"); err != nil {
		return err
	}
	si := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{}))}
	var pi windows.ProcessInformation
	if err := windows.CreateProcessAsUser(tok, appName, cmdLine, nil, nil, false, 0, nil, nil, &si, &pi); err != nil {
		return fmt.Errorf("start without administrator rights: %w", err)
	}
	windows.CloseHandle(pi.Thread)
	windows.CloseHandle(pi.Process)
	return nil
}

func utf16(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		panic(err) // only constant names without NUL reach here
	}
	return p
}

// SingleInstance holds a named mutex in the session namespace.
func (windowsPlatform) SingleInstance() (func(), error) {
	h, err := windows.CreateMutex(nil, false, utf16(mutexName))
	if err != nil {
		if h != 0 {
			windows.CloseHandle(h)
		}
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return nil, ErrAlreadyRunning
		}
		return nil, fmt.Errorf("instance lock: %w", err)
	}
	return func() { windows.CloseHandle(h) }, nil
}

func agentRunning() bool {
	h, err := windows.OpenMutex(windows.SYNCHRONIZE, false, utf16(mutexName))
	if err != nil {
		return false
	}
	windows.CloseHandle(h)
	return true
}

// openStopEvent creates or opens the auto-reset stop event.
func openStopEvent() (windows.Handle, error) {
	h, err := windows.CreateEvent(nil, 0, 0, utf16(stopEventName))
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return 0, fmt.Errorf("stop event: %w", err)
	}
	return h, nil
}

// StopSignal waits on the named stop event in the background.
func (windowsPlatform) StopSignal() (<-chan struct{}, func(), error) {
	ev, err := openStopEvent()
	if err != nil {
		return nil, nil, err
	}
	quit, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(ev)
		return nil, nil, fmt.Errorf("stop event: %w", err)
	}
	stop := make(chan struct{})
	waiterDone := make(chan struct{})
	go func() {
		defer close(waiterDone)
		i, err := windows.WaitForMultipleObjects([]windows.Handle{ev, quit}, false, windows.INFINITE)
		if err == nil && i == windows.WAIT_OBJECT_0 {
			close(stop)
		}
	}()
	release := func() {
		windows.SetEvent(quit)
		<-waiterDone
		windows.CloseHandle(quit)
		windows.CloseHandle(ev)
	}
	return stop, release, nil
}

// StopRunning signals a running agent and waits for its mutex to go away.
func (windowsPlatform) StopRunning(timeout time.Duration) error {
	if !agentRunning() {
		return nil
	}
	ev, err := openStopEvent()
	if err != nil {
		return err
	}
	defer windows.CloseHandle(ev)
	if err := windows.SetEvent(ev); err != nil {
		return fmt.Errorf("signal running agent: %w", err)
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !agentRunning() {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("the running agent did not stop; end doofer-agent.exe in Task Manager and try again")
}

// EnableAutostart registers the agent under HKCU\...\Run, which starts it at
// sign-in as that user with no elevation.
func (windowsPlatform) EnableAutostart(exe string, args []string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("autostart: %w", err)
	}
	defer k.Close()
	cmd := syscall.EscapeArg(exe)
	for _, a := range args {
		cmd += " " + syscall.EscapeArg(a)
	}
	if err := k.SetStringValue(runValueName, cmd); err != nil {
		return fmt.Errorf("autostart: %w", err)
	}
	return nil
}

func (windowsPlatform) DisableAutostart() error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("autostart: %w", err)
	}
	defer k.Close()
	if err := k.DeleteValue(runValueName); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return fmt.Errorf("autostart: %w", err)
	}
	return nil
}

func (windowsPlatform) StartDetached(exe string, args []string) error {
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
		HideWindow:    true,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start agent: %w", err)
	}
	return cmd.Process.Release()
}

const idYes = 6

// Confirm shows a Yes/No box with No as the default button. Very long texts
// (big scripts) are also opened in Notepad so all of it can be read.
func (windowsPlatform) Confirm(title, message string) bool {
	if len(message) > 2500 {
		if dir, err := (windowsPlatform{}).DataDir(); err == nil {
			path := filepath.Join(dir, "approve-review.txt")
			if os.WriteFile(path, []byte(strings.ReplaceAll(message, "\n", "\r\n")), 0o600) == nil {
				shellOpen(path, nil)
				message = message[:2000] + "\n…\n\nThe full text is open in Notepad. Read all of it before answering."
			}
		}
	}
	t, err1 := windows.UTF16PtrFromString(title)
	m, err2 := windows.UTF16PtrFromString(message)
	if err1 != nil || err2 != nil {
		return false
	}
	flags := uint32(windows.MB_YESNO | windows.MB_ICONWARNING | windows.MB_DEFBUTTON2 | windows.MB_SETFOREGROUND)
	ret, _ := windows.MessageBox(0, m, t, flags)
	return ret == idYes
}

// Notify shows a message box; the agent is built without a console window.
func (windowsPlatform) Notify(title, message string, isError bool) {
	flags := uint32(windows.MB_OK | windows.MB_SETFOREGROUND | windows.MB_ICONINFORMATION)
	if isError {
		flags = uint32(windows.MB_OK | windows.MB_SETFOREGROUND | windows.MB_ICONERROR)
	}
	t, err1 := windows.UTF16PtrFromString(title)
	m, err2 := windows.UTF16PtrFromString(message)
	if err1 != nil || err2 != nil {
		return
	}
	windows.MessageBox(0, m, t, flags)
}
