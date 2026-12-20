package action

import (
	"fmt"
	"strconv"
	"strings"
)

// Describe renders exactly what an action does, for the approval prompt on
// the PC. Nothing that affects the run is left out.
func Describe(d Definition) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%q (action %d, version %d)\n", d.Name, d.ActionID, d.Version)
	switch d.Kind {
	case KindOpen:
		if name, ok := d.URLParam(); ok {
			fmt.Fprintf(&b, "Opens a LINK sent from the owner's phone in the default browser: {%s}, a different one each time\n", name)
		} else {
			fmt.Fprintf(&b, "Opens: %s\n", d.Target)
		}
		writeArgs(&b, d.Args)
	case KindVolume:
		if d.Mode == VolumeSet {
			fmt.Fprintf(&b, "Sets the volume to %s%%\n", d.Level)
		} else {
			b.WriteString("Toggles mute\n")
		}
	case KindPower:
		switch d.Mode {
		case PowerShutdown:
			b.WriteString("SHUTS DOWN this computer\n")
		case PowerReboot:
			b.WriteString("REBOOTS this computer\n")
		case PowerSleep:
			b.WriteString("Puts this computer to sleep\n")
		}
	case KindInfo:
		switch d.Mode {
		case InfoCPUTemp:
			b.WriteString("Reports the CPU temperature\n")
		case InfoScreenshot:
			b.WriteString("Takes a SCREENSHOT of all monitors and sends it to the server (only the action's owner sees it)\n")
		case InfoScreenshotMain:
			b.WriteString("Takes a SCREENSHOT of the main monitor and sends it to the server (only the action's owner sees it)\n")
		case InfoDiagnostics:
			b.WriteString("Reports how the Doofer agent is doing: connection, rights, the active app, recent runs and the end of its log\n")
		default:
			b.WriteString("Reports a system summary (uptime, load, memory, disk)\n")
		}
	case KindScript:
		// Every script line is prefixed, so script text can never pass for
		// the description's own lines (a fake "end of script" marker).
		lines := strings.Split(strings.TrimSuffix(d.Script, "\n"), "\n")
		fmt.Fprintf(&b, "Runs this %s script (%d lines, each shown after \"| \"):\n", d.Shell, len(lines))
		for _, l := range lines {
			b.WriteString("| " + l + "\n")
		}
		writeArgs(&b, d.Args)
	case KindKeys:
		fmt.Fprintf(&b, "Presses: %s\n", d.Keys)
	case KindWindows:
		fmt.Fprintf(&b, "Shows the controller (Home Assistant) the WINDOW TITLES, app names and icons of the first %d windows of the Alt-Tab list, while this action is approved, and brings the window chosen from that list to the front\n", MaxWindows)
	default:
		fmt.Fprintf(&b, "Unknown kind %q\n", d.Kind)
	}
	if len(d.Params) > 0 {
		b.WriteString("Values chosen when run:\n")
		for _, p := range d.Params {
			fmt.Fprintf(&b, "  {%s}: %s\n", p.Name, describeParam(p))
		}
	}
	fmt.Fprintf(&b, "Time limit: %d s\n", d.TimeoutSeconds)
	return b.String()
}

func writeArgs(b *strings.Builder, args []string) {
	if len(args) == 0 {
		b.WriteString("Arguments: none\n")
		return
	}
	b.WriteString("Arguments (each passed as one argument):\n")
	for i, a := range args {
		fmt.Fprintf(b, "  %d: %s\n", i+1, a)
	}
}

func describeParam(p Param) string {
	switch p.Type {
	case ParamInt:
		return fmt.Sprintf("whole number %d..%d", p.Min, p.Max)
	case ParamURL:
		return "a web address, http:// or https:// only (no files, scripts or app links)"
	}
	return "one of " + strings.Join(p.Options, " | ")
}

// ParseParams reads the one-per-line parameter syntax:
//
//	level int 0..100
//	profile enum quiet|normal|loud
//	link url
func ParseParams(text string) ([]Param, error) {
	var params []Param
	for i, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == ParamURL {
			params = append(params, Param{Name: fields[0], Type: ParamURL})
			continue
		}
		if len(fields) != 3 {
			return nil, fmt.Errorf("parameters line %d: write \"name int MIN..MAX\", \"name enum a|b|c\" or \"name url\"", i+1)
		}
		p := Param{Name: fields[0], Type: fields[1]}
		switch p.Type {
		case ParamInt:
			lo, hi, ok := strings.Cut(fields[2], "..")
			min, err1 := strconv.Atoi(lo)
			max, err2 := strconv.Atoi(hi)
			if !ok || err1 != nil || err2 != nil {
				return nil, fmt.Errorf("parameters line %d: range must look like 0..100", i+1)
			}
			p.Min, p.Max = min, max
		case ParamEnum:
			p.Options = strings.Split(fields[2], "|")
		default:
			return nil, fmt.Errorf("parameters line %d: type must be int, enum or url", i+1)
		}
		params = append(params, p)
	}
	if err := validateParams(params); err != nil {
		return nil, err
	}
	return params, nil
}

// FormatParams is the inverse of ParseParams.
func FormatParams(params []Param) string {
	var lines []string
	for _, p := range params {
		if p.Type == ParamInt {
			lines = append(lines, fmt.Sprintf("%s int %d..%d", p.Name, p.Min, p.Max))
		} else if p.Type == ParamURL {
			lines = append(lines, p.Name+" url")
		} else {
			lines = append(lines, fmt.Sprintf("%s enum %s", p.Name, strings.Join(p.Options, "|")))
		}
	}
	return strings.Join(lines, "\n")
}
