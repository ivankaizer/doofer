//go:build !windows

package agent

import "errors"

var errNoSwitcher = errors.New("the window switcher works on Windows only")

func platformListWindows(max int) ([]window, error) { return nil, errNoSwitcher }

func platformFocusWindow(w window) error { return errNoSwitcher }
