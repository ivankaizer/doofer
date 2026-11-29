//go:build !windows && !linux

package agent

func platformDiagnostics() []string { return nil }
