// Package action defines what an action is.
//
// A controller (Home Assistant) only proposes actions; the PC decides. The
// agent hashes the exact Definition it is asked to run (KeyedHash) and runs
// it only if that hash was approved on the PC. So everything that influences
// what runs lives in Definition, and the hash covers all of it: any edit
// (even a rename) makes a new hash, which needs a new approval.
//
// Typed parameters are validated against the approved schema and are only
// ever substituted as whole arguments ("{level}"), never spliced into a
// shell string.
package action

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Kinds of action.
const (
	KindOpen   = "open"   // open an app, file or URL
	KindVolume = "volume" // set the volume or toggle mute
	KindPower  = "power"  // shut down, reboot, sleep
	KindInfo   = "info"   // report CPU temperature or a system summary
	KindScript = "script" // run a bash, sh or PowerShell script
	KindKeys   = "keys"   // press a key combination
	// KindWindows lists the windows of the Alt-Tab list for the controller
	// and brings the one a press names to the front.
	KindWindows = "windows"
)

// Kinds lists every kind with a label.
var Kinds = []struct{ Kind, Label string }{
	{KindOpen, "Open an app, file or URL"},
	{KindVolume, "Volume"},
	{KindInfo, "Info (CPU temperature, system summary, screenshot, diagnostics)"},
	{KindScript, "Script (bash, sh, PowerShell)"},
	{KindKeys, "Key press"},
	{KindPower, "Power (shut down, reboot, sleep)"},
	{KindWindows, "Window switcher (the Alt-Tab list)"},
}

// Modes per kind.
const (
	VolumeSet        = "set"
	VolumeToggleMute = "toggle_mute"
	PowerShutdown    = "shutdown"
	PowerReboot      = "reboot"
	PowerSleep       = "sleep"
	InfoCPUTemp      = "cpu_temp"
	InfoSystem       = "system"
	// InfoDiagnostics reports how the agent itself is doing: connection,
	// rights, what is on screen, recent runs and the end of its log.
	InfoDiagnostics = "diagnostics"
	// InfoScreenshot captures every monitor as one image; InfoScreenshotMain
	// only the primary one. The image goes to the action's owner only.
	InfoScreenshot     = "screenshot"
	InfoScreenshotMain = "screenshot_main"
)

// Shells a script can run in.
var Shells = []string{"bash", "sh", "powershell", "pwsh"}

// Param types.
const (
	ParamInt  = "int"
	ParamEnum = "enum"
	// ParamURL is a web address (http or https only, see NormalizeURL). It
	// can only be the whole target of an open action: the PC approves
	// "open whatever link I send" once, and every link is checked against
	// that rule on the server and again on the PC.
	ParamURL = "url"
)

// Param is a typed value chosen when the action is run.
type Param struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Min     int      `json:"min,omitempty"`
	Max     int      `json:"max,omitempty"`
	Options []string `json:"options,omitempty"`
}

// Definition is exactly what the PC approves and runs. Field order is fixed
// (it is a struct, not a map), so json.Marshal is a stable encoding to hash.
type Definition struct {
	ActionID int64  `json:"action_id"`
	Version  int    `json:"version"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`

	Mode   string   `json:"mode,omitempty"`   // volume, power, info
	Target string   `json:"target,omitempty"` // open: program, file or URL
	Shell  string   `json:"shell,omitempty"`  // script
	Script string   `json:"script,omitempty"` // script body
	Keys   string   `json:"keys,omitempty"`   // keys: e.g. "alt+tab"
	Level  string   `json:"level,omitempty"`  // volume set: "0".."100" or "{param}"
	Args   []string `json:"args,omitempty"`   // open, script; "{param}" is a placeholder

	Params         []Param `json:"params,omitempty"`
	TimeoutSeconds int     `json:"timeout_seconds"`
}

// Fingerprint is the short form of a hash shown to people on both ends.
func Fingerprint(hash string) string {
	if len(hash) < 12 {
		return hash
	}
	return hash[:4] + "-" + hash[4:8] + "-" + hash[8:12]
}

const (
	MaxNameLen     = 64
	MaxTargetLen   = 1024
	MaxArgLen      = 1024
	MaxArgs        = 20
	MaxScriptBytes = 64 << 10
	MaxParams      = 5
	MaxEnumOptions = 20
	MaxTimeout     = 600
	DefaultTimeout = 30
	paramLimit     = 1_000_000_000
)

var (
	paramNameRE   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	placeholderRE = regexp.MustCompile(`^\{([a-z][a-z0-9_]{0,31})\}$`)

	embeddedPlaceholderRE = regexp.MustCompile(`\{[a-z][a-z0-9_]{0,31}\}`)
)

// placeholder returns the param name if s is exactly "{name}".
func placeholder(s string) (string, bool) {
	m := placeholderRE.FindStringSubmatch(s)
	if m == nil {
		return "", false
	}
	return m[1], true
}

func cleanText(s string, allowNewlines bool) error {
	if !utf8.ValidString(s) {
		return errors.New("is not valid UTF-8")
	}
	for _, r := range s {
		if allowNewlines && (r == '\n' || r == '\t') {
			continue
		}
		if r == 0 || unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return fmt.Errorf("contains the control character %U", r)
		}
	}
	return nil
}

// Validate checks a definition completely. The server calls it before saving
// and the agent before approving and before running.
func (d Definition) Validate() error {
	if err := ValidateName(d.Name); err != nil {
		return err
	}
	if d.TimeoutSeconds < 1 || d.TimeoutSeconds > MaxTimeout {
		return fmt.Errorf("timeout must be 1 to %d seconds", MaxTimeout)
	}
	if err := validateParams(d.Params); err != nil {
		return err
	}
	used := map[string]bool{}

	empty := func(fields map[string]string) error {
		for name, v := range fields {
			if v != "" {
				return fmt.Errorf("%s does not apply to a %s action", name, d.Kind)
			}
		}
		return nil
	}
	noArgs := func() error {
		if len(d.Args) > 0 {
			return fmt.Errorf("arguments do not apply to a %s action", d.Kind)
		}
		return nil
	}
	noParams := func() error {
		if len(d.Params) > 0 {
			return fmt.Errorf("parameters do not apply to this %s action", d.Kind)
		}
		return nil
	}

	switch d.Kind {
	case KindOpen:
		if err := empty(map[string]string{"mode": d.Mode, "shell": d.Shell, "script": d.Script, "keys": d.Keys, "level": d.Level}); err != nil {
			return err
		}
		if strings.TrimSpace(d.Target) == "" || len(d.Target) > MaxTargetLen {
			return fmt.Errorf("target must be 1 to %d characters", MaxTargetLen)
		}
		if err := cleanText(d.Target, false); err != nil {
			return fmt.Errorf("target %w", err)
		}
		if strings.HasPrefix(strings.TrimSpace(d.Target), "-") {
			// A program would read it as an option.
			return fmt.Errorf("target can't start with -")
		}
		if name, ok := placeholder(d.Target); ok {
			// The target is chosen per run: only ever a web address, and
			// nothing else may ride along with it.
			p, declared := d.param(name)
			if !declared || p.Type != ParamURL {
				return fmt.Errorf("target {%s} needs a parameter \"%s url\"", name, name)
			}
			if len(d.Args) > 0 || len(d.Params) != 1 {
				return errors.New("an action that opens a link takes no arguments and no other parameters")
			}
			used[name] = true
		} else if embeddedPlaceholderRE.MatchString(d.Target) {
			return fmt.Errorf("target %q: a {placeholder} must be the whole target", d.Target)
		}
		if err := d.validateArgs(used); err != nil {
			return err
		}
	case KindVolume:
		if err := empty(map[string]string{"target": d.Target, "shell": d.Shell, "script": d.Script, "keys": d.Keys}); err != nil {
			return err
		}
		if err := noArgs(); err != nil {
			return err
		}
		switch d.Mode {
		case VolumeSet:
			if err := d.validateLevel(used); err != nil {
				return err
			}
		case VolumeToggleMute:
			if d.Level != "" {
				return errors.New("level does not apply to toggling mute")
			}
			if err := noParams(); err != nil {
				return err
			}
		default:
			return fmt.Errorf("volume mode must be %q or %q", VolumeSet, VolumeToggleMute)
		}
	case KindPower:
		if err := empty(map[string]string{"target": d.Target, "shell": d.Shell, "script": d.Script, "keys": d.Keys, "level": d.Level}); err != nil {
			return err
		}
		if err := noArgs(); err != nil {
			return err
		}
		if err := noParams(); err != nil {
			return err
		}
		if d.Mode != PowerShutdown && d.Mode != PowerReboot && d.Mode != PowerSleep {
			return fmt.Errorf("power mode must be %q, %q or %q", PowerShutdown, PowerReboot, PowerSleep)
		}
	case KindInfo:
		if err := empty(map[string]string{"target": d.Target, "shell": d.Shell, "script": d.Script, "keys": d.Keys, "level": d.Level}); err != nil {
			return err
		}
		if err := noArgs(); err != nil {
			return err
		}
		if err := noParams(); err != nil {
			return err
		}
		if !d.IsScreenshot() && d.Mode != InfoCPUTemp && d.Mode != InfoSystem && d.Mode != InfoDiagnostics {
			return fmt.Errorf("info mode must be %q, %q, %q, %q or %q", InfoCPUTemp, InfoSystem, InfoScreenshot, InfoScreenshotMain, InfoDiagnostics)
		}
	case KindScript:
		if err := empty(map[string]string{"mode": d.Mode, "target": d.Target, "keys": d.Keys, "level": d.Level}); err != nil {
			return err
		}
		if !contains(Shells, d.Shell) {
			return fmt.Errorf("shell must be one of %s", strings.Join(Shells, ", "))
		}
		if strings.TrimSpace(d.Script) == "" || len(d.Script) > MaxScriptBytes {
			return fmt.Errorf("script must be 1 byte to %d KB", MaxScriptBytes>>10)
		}
		if strings.Contains(d.Script, "\r") {
			return errors.New("script must use \\n line endings")
		}
		if err := cleanText(d.Script, true); err != nil {
			return fmt.Errorf("script %w", err)
		}
		if err := d.validateArgs(used); err != nil {
			return err
		}
	case KindKeys:
		if err := empty(map[string]string{"mode": d.Mode, "target": d.Target, "shell": d.Shell, "script": d.Script, "level": d.Level}); err != nil {
			return err
		}
		if err := noArgs(); err != nil {
			return err
		}
		if err := noParams(); err != nil {
			return err
		}
		norm, err := NormalizeKeys(d.Keys)
		if err != nil {
			return err
		}
		if norm != d.Keys {
			return fmt.Errorf("keys must be written as %q", norm)
		}
	case KindWindows:
		if err := empty(map[string]string{"mode": d.Mode, "target": d.Target, "shell": d.Shell, "script": d.Script, "keys": d.Keys, "level": d.Level}); err != nil {
			return err
		}
		if err := noArgs(); err != nil {
			return err
		}
		if err := noParams(); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown kind %q", d.Kind)
	}

	for _, p := range d.Params {
		if !used[p.Name] {
			return fmt.Errorf("parameter %q is never used; put {%s} where its value goes", p.Name, p.Name)
		}
	}
	return nil
}

func (d Definition) param(name string) (Param, bool) {
	for _, p := range d.Params {
		if p.Name == name {
			return p, true
		}
	}
	return Param{}, false
}

func (d Definition) validateArgs(used map[string]bool) error {
	if len(d.Args) > MaxArgs {
		return fmt.Errorf("at most %d arguments", MaxArgs)
	}
	for _, a := range d.Args {
		if a == "" || len(a) > MaxArgLen {
			return fmt.Errorf("each argument must be 1 to %d characters", MaxArgLen)
		}
		if err := cleanText(a, false); err != nil {
			return fmt.Errorf("argument %w", err)
		}
		if name, ok := placeholder(a); ok {
			p, declared := d.param(name)
			if !declared {
				return fmt.Errorf("argument {%s} has no matching parameter", name)
			}
			if p.Type == ParamURL {
				return fmt.Errorf("argument {%s}: a web address can only be the target of an open action", name)
			}
			used[name] = true
		} else if embeddedPlaceholderRE.MatchString(a) {
			// "--level={level}" would be passed literally; say so instead.
			return fmt.Errorf("argument %q: a {placeholder} must be a whole argument on its own line", a)
		}
	}
	return nil
}

func (d Definition) validateLevel(used map[string]bool) error {
	if name, ok := placeholder(d.Level); ok {
		p, declared := d.param(name)
		if !declared {
			return fmt.Errorf("level {%s} has no matching parameter", name)
		}
		if p.Type != ParamInt || p.Min < 0 || p.Max > 100 {
			return fmt.Errorf("parameter %q must be a whole number within 0..100 to set the volume", name)
		}
		used[name] = true
		return nil
	}
	if len(d.Params) > 0 {
		return errors.New("a fixed volume level takes no parameters")
	}
	n, err := strconv.Atoi(d.Level)
	if err != nil || n < 0 || n > 100 || strconv.Itoa(n) != d.Level {
		return errors.New("level must be a whole number from 0 to 100, or {param}")
	}
	return nil
}

func validateParams(params []Param) error {
	if len(params) > MaxParams {
		return fmt.Errorf("at most %d parameters", MaxParams)
	}
	seen := map[string]bool{}
	for _, p := range params {
		if !paramNameRE.MatchString(p.Name) {
			return fmt.Errorf("parameter name %q must be lower case letters, digits or _ and start with a letter", p.Name)
		}
		if seen[p.Name] {
			return fmt.Errorf("parameter %q is declared twice", p.Name)
		}
		seen[p.Name] = true
		switch p.Type {
		case ParamInt:
			if len(p.Options) > 0 {
				return fmt.Errorf("parameter %q: a number has no options", p.Name)
			}
			if p.Min > p.Max || p.Min < -paramLimit || p.Max > paramLimit {
				return fmt.Errorf("parameter %q: range must be min..max within ±%d", p.Name, paramLimit)
			}
		case ParamEnum:
			if p.Min != 0 || p.Max != 0 {
				return fmt.Errorf("parameter %q: a choice has no range", p.Name)
			}
			if len(p.Options) == 0 || len(p.Options) > MaxEnumOptions {
				return fmt.Errorf("parameter %q needs 1 to %d options", p.Name, MaxEnumOptions)
			}
			opts := map[string]bool{}
			for _, o := range p.Options {
				if o == "" || len(o) > 64 || strings.TrimSpace(o) != o {
					return fmt.Errorf("parameter %q: options must be 1 to 64 characters without surrounding spaces", p.Name)
				}
				if err := cleanText(o, false); err != nil {
					return fmt.Errorf("parameter %q option %w", p.Name, err)
				}
				if opts[o] {
					return fmt.Errorf("parameter %q lists %q twice", p.Name, o)
				}
				opts[o] = true
			}
		case ParamURL:
			if p.Min != 0 || p.Max != 0 || len(p.Options) > 0 {
				return fmt.Errorf("parameter %q: a web address has no range and no options", p.Name)
			}
		default:
			return fmt.Errorf("parameter %q: type must be %q, %q or %q", p.Name, ParamInt, ParamEnum, ParamURL)
		}
	}
	return nil
}

// ValidateValues checks run-time values against the schema and returns them
// in canonical form. Every parameter needs a value; unknown names are refused.
func ValidateValues(params []Param, values map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(params))
	for name := range values {
		found := false
		for _, p := range params {
			if p.Name == name {
				found = true
			}
		}
		if !found {
			return nil, fmt.Errorf("unknown parameter %q", name)
		}
	}
	for _, p := range params {
		v, ok := values[p.Name]
		if !ok {
			return nil, fmt.Errorf("%s: a value is required", p.Name)
		}
		switch p.Type {
		case ParamInt:
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return nil, fmt.Errorf("%s: %q is not a whole number", p.Name, v)
			}
			if n < p.Min || n > p.Max {
				return nil, fmt.Errorf("%s: must be from %d to %d", p.Name, p.Min, p.Max)
			}
			out[p.Name] = strconv.Itoa(n)
		case ParamEnum:
			if !contains(p.Options, v) {
				return nil, fmt.Errorf("%s: must be one of %s", p.Name, strings.Join(p.Options, ", "))
			}
			out[p.Name] = v
		case ParamURL:
			u, err := NormalizeURL(v)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", p.Name, err)
			}
			out[p.Name] = u
		default:
			return nil, fmt.Errorf("%s: unknown type", p.Name)
		}
	}
	return out, nil
}

// WindowParam is the one value a press of a windows action carries: the
// window to bring to the front, by the id the agent listed it under.
const WindowParam = "window"

// MaxWindows is how many windows of the Alt-Tab list the agent shows the
// controller: the first ones, in Alt-Tab order.
const MaxWindows = 8

var windowIDRE = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

// ValidateWindowValues checks the values of a press of a windows action:
// exactly one, the id of a window ("window": decimal digits). Whether that
// window is in the Alt-Tab list right now is the agent's to check.
func ValidateWindowValues(values map[string]string) (map[string]string, error) {
	for name := range values {
		if name != WindowParam {
			return nil, fmt.Errorf("unknown parameter %q", name)
		}
	}
	v, ok := values[WindowParam]
	if !ok {
		return nil, fmt.Errorf("%s: a value is required", WindowParam)
	}
	if !windowIDRE.MatchString(v) {
		return nil, fmt.Errorf("%s: %q is not a window id", WindowParam, v)
	}
	return map[string]string{WindowParam: v}, nil
}

// ExpandArgs replaces whole-argument placeholders with validated values. Each
// value stays one argument, whatever it contains.
func ExpandArgs(args []string, values map[string]string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		if name, ok := placeholder(a); ok {
			out[i] = values[name]
		} else {
			out[i] = a
		}
	}
	return out
}

// LevelValue returns the volume level for a run.
func (d Definition) LevelValue(values map[string]string) (int, error) {
	s := d.Level
	if name, ok := placeholder(s); ok {
		s = values[name]
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > 100 {
		return 0, fmt.Errorf("volume level %q out of range", s)
	}
	return n, nil
}

// URLParam returns the name of the parameter that carries the link, if this
// action opens a web address chosen per run (target "{name}").
func (d Definition) URLParam() (string, bool) {
	if d.Kind != KindOpen {
		return "", false
	}
	name, ok := placeholder(d.Target)
	if !ok {
		return "", false
	}
	if p, declared := d.param(name); !declared || p.Type != ParamURL {
		return "", false
	}
	return name, true
}

// TargetValue returns what an open action opens in this run. For a target
// chosen per run it accepts only an already normalized http(s) address.
// The agent passes it the output of ValidateValues, which always is one (and
// refuses a link the server sent in any other form before it gets here, see
// handleRun); this check is a second line of defence for a caller that
// builds a plan without validating the values first.
func (d Definition) TargetValue(values map[string]string) (string, error) {
	name, ok := placeholder(d.Target)
	if !ok {
		return d.Target, nil
	}
	if _, isURL := d.URLParam(); !isURL {
		return "", fmt.Errorf("target {%s} is not a web address parameter", name)
	}
	u, err := NormalizeURL(values[name])
	if err != nil || u != values[name] {
		return "", fmt.Errorf("%s: not a plain http(s) address", name)
	}
	return u, nil
}

// IsScreenshot reports whether the action's result is an image of the screen.
func (d Definition) IsScreenshot() bool {
	return d.Kind == KindInfo && (d.Mode == InfoScreenshot || d.Mode == InfoScreenshotMain)
}

// NeedsConfirm reports whether running asks for confirmation first: when
// there are values to choose, or the action powers the PC off.
func (d Definition) NeedsConfirm() bool {
	return len(d.Params) > 0 || d.Kind == KindPower
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// ValidateName checks the name of an action.
func ValidateName(name string) error {
	if strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > MaxNameLen {
		return fmt.Errorf("name must be 1 to %d characters", MaxNameLen)
	}
	if err := cleanText(name, false); err != nil {
		return fmt.Errorf("name %w", err)
	}
	return nil
}
