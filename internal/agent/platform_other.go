//go:build !windows && !linux

package agent

import (
	"context"
	"fmt"
	"os"
	"time"
)

// The agent supports only Windows. On other systems the package still
// builds, but every platform operation fails and the commands refuse to run.
type unsupportedPlatform struct{}

// NewPlatform returns a platform that refuses to run.
func NewPlatform() Platform { return unsupportedPlatform{} }

func (unsupportedPlatform) Name() string                           { return "unsupported" }
func (unsupportedPlatform) Hostname() string                       { h, _ := os.Hostname(); return h }
func (unsupportedPlatform) DataDir() (string, error)               { return "", ErrUnsupported }
func (unsupportedPlatform) InstallPath() (string, error)           { return "", ErrUnsupported }
func (unsupportedPlatform) Protect([]byte) ([]byte, error)         { return nil, ErrUnsupported }
func (unsupportedPlatform) Unprotect([]byte) ([]byte, error)       { return nil, ErrUnsupported }
func (unsupportedPlatform) CheckUnprivileged() error               { return ErrUnsupported }
func (unsupportedPlatform) RelaunchUnprivileged() error            { return ErrUnsupported }
func (unsupportedPlatform) SingleInstance() (func(), error)        { return nil, ErrUnsupported }
func (unsupportedPlatform) StopRunning(time.Duration) error        { return ErrUnsupported }
func (unsupportedPlatform) EnableAutostart(string, []string) error { return ErrUnsupported }
func (unsupportedPlatform) DisableAutostart() error                { return ErrUnsupported }
func (unsupportedPlatform) RegisterApp(string, string) error       { return ErrUnsupported }
func (unsupportedPlatform) UnregisterApp() error                   { return ErrUnsupported }
func (unsupportedPlatform) StartDetached(string, []string) error   { return ErrUnsupported }

func (unsupportedPlatform) StopSignal() (<-chan struct{}, func(), error) {
	return nil, nil, ErrUnsupported
}

func (unsupportedPlatform) Notify(title, message string, isError bool) {
	fmt.Fprintf(os.Stderr, "%s: %s\n", title, message)
}

func (unsupportedPlatform) Confirm(string, string) bool { return false }

// RunTray has no tray to show here: it just waits.
func (unsupportedPlatform) RunTray(ctx context.Context, _ Tray) { <-ctx.Done() }
