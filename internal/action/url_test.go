package action

import (
	"strings"
	"testing"
)

func openLink() Definition {
	d := OpenLinkPreset.Def
	d.ActionID, d.Version = 7, 1
	return d
}

func TestNormalizeURLAcceptsOnlyPlainWebAddresses(t *testing.T) {
	good := map[string]string{
		"https://example.com":                          "https://example.com",
		"  http://Example.COM/a?b=c#d \n":              "http://example.com/a?b=c#d",
		"HTTPS://example.com/":                         "https://example.com/",
		"https://example.com:8443/x":                   "https://example.com:8443/x",
		"http://192.168.1.10:8080/":                    "http://192.168.1.10:8080/",
		"http://[::1]:8080/":                           "http://[::1]:8080/",
		"https://ru.wikipedia.org/wiki/Кот":            "https://ru.wikipedia.org/wiki/%D0%9A%D0%BE%D1%82",
		"https://пример.рф/":                           "https://пример.рф/",
		"https://example.com/a%20b?q=%D0%B0&x=1+2":     "https://example.com/a%20b?q=%D0%B0&x=1+2",
		"https://example.com/watch?v=dQw4&t=1m(2)":     "https://example.com/watch?v=dQw4&t=1m(2)",
		`https://example.com/a b"c?q="x" --flag`:       "https://example.com/a%20b%22c?q=%22x%22%20--flag",
		"https://example.com/100%?p=%zz":               "https://example.com/100%25?p=%25zz",
		"https://example.com/a'b|c^d`e{f}\\g<h>":       "https://example.com/a%27b%7Cc%5Ed%60e%7Bf%7D%5Cg%3Ch%3E",
		"https://example.com/#frag ment":               "https://example.com/#frag%20ment",
		"https://example.com/path?next=javascript:x()": "https://example.com/path?next=javascript:x()",
	}
	for in, want := range good {
		got, err := NormalizeURL(in)
		if err != nil || got != want {
			t.Errorf("NormalizeURL(%q) = %q, %v; want %q", in, got, err, want)
			continue
		}
		if again, err := NormalizeURL(got); err != nil || again != got {
			t.Errorf("not stable: %q -> %q, %v", got, again, err)
		}
		if strings.ContainsAny(got, " \"'<>\\^`{|}") {
			t.Errorf("NormalizeURL(%q) = %q keeps an unsafe character", in, got)
		}
	}

	bad := []string{
		"",
		"   ",
		"example.com",
		"www.example.com/page",
		"/etc/passwd",
		"file:///C:/Windows/System32/calc.exe",
		"FILE://server/share/x.exe",
		"javascript:alert(1)",
		"JavaScript://example.com/%0aalert(1)",
		"data:text/html,<script>alert(1)</script>",
		"vbscript:msgbox(1)",
		"steam://run/1",
		"ms-settings:",
		"search-ms:query=x",
		"spotify:track:1",
		"ftp://example.com/",
		"ws://example.com/",
		"about:blank",
		"C:\\Windows\\System32\\calc.exe",
		"\\\\server\\share\\x.exe",
		"calc.exe",
		"http:example.com",
		"http:/example.com",
		"https://",
		"https:///path",
		"https://user:pass@example.com/",
		"https://example.com@evil.example/",
		"https://exa mple.com/",
		"https://example.com:port/",
		`https://exam"ple.com/`,
		"https://exam<ple.com/",
		"https://-option.example/",
		"https://[fe80::1%25eth0]/",
		"https://example.com/\x00",
		"https://example.com/a\nb",
		"https://example.com/\u202Egpj.exe",
		"-https://example.com",
		"https://example.com/" + strings.Repeat("a", MaxURLLen),
	}
	for _, in := range bad {
		if got, err := NormalizeURL(in); err == nil {
			t.Errorf("NormalizeURL(%q) = %q, want an error", in, got)
		}
	}
}

func TestFindURLInSharedText(t *testing.T) {
	cases := map[string]string{
		"https://example.com/a":                                    "https://example.com/a",
		"Look at this: https://example.com/a?b=1.":                 "https://example.com/a?b=1",
		"Смотри https://youtu.be/dQw4w9WgXcQ?si=abc — огонь":       "https://youtu.be/dQw4w9WgXcQ?si=abc",
		"Title of the page\nhttps://example.com/x\n\nSent from X":  "https://example.com/x",
		"(see https://en.wikipedia.org/wiki/Go_(game))":            "https://en.wikipedia.org/wiki/Go_(game)",
		"«https://example.com/q»":                                  "https://example.com/q",
		"<https://example.com/b>, thanks!":                         "https://example.com/b",
		"HTTP://EXAMPLE.COM/Up":                                    "http://example.com/Up",
		"javascript:alert(1) then https://example.com/safe":        "https://example.com/safe",
		"https://user:pw@evil.example/ or https://example.com/ok!": "https://example.com/ok",
	}
	for in, want := range cases {
		if got, ok := FindURL(in); !ok || got != want {
			t.Errorf("FindURL(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "just words", "file:///etc/passwd", "javascript:alert(1)", "example.com", "xhttps://"} {
		if got, ok := FindURL(in); ok {
			t.Errorf("FindURL(%q) = %q, want nothing", in, got)
		}
	}
}

func TestOpenLinkActionTakesOnlyAURL(t *testing.T) {
	d := openLink()
	if err := d.Validate(); err != nil {
		t.Fatalf("the Open link preset is invalid: %v", err)
	}
	if name, ok := d.URLParam(); !ok || name != "url" {
		t.Fatalf("URLParam = %q, %v", name, ok)
	}
	if !d.NeedsConfirm() {
		t.Fatal("an action with a value to choose must ask first")
	}
	desc := Describe(d)
	for _, want := range []string{"LINK", "{url}", "http:// or https:// only"} {
		if !strings.Contains(desc, want) {
			t.Errorf("the approval text lacks %q:\n%s", want, desc)
		}
	}

	// The run value: normalized on the way in, anything else refused.
	vals, err := ValidateValues(d.Params, map[string]string{"url": " https://Example.com/a b "})
	if err != nil || vals["url"] != "https://example.com/a%20b" {
		t.Fatalf("ValidateValues = %v, %v", vals, err)
	}
	for _, v := range []string{"file:///C:/x.exe", "javascript:alert(1)", "steam://run/1", "calc.exe", "", "https://u:p@example.com"} {
		if _, err := ValidateValues(d.Params, map[string]string{"url": v}); err == nil {
			t.Errorf("value %q accepted", v)
		}
	}
	if _, err := ValidateValues(d.Params, map[string]string{}); err == nil {
		t.Error("a missing link accepted")
	}

	// TargetValue is the PC's last check: it takes only the canonical form.
	if got, err := d.TargetValue(vals); err != nil || got != "https://example.com/a%20b" {
		t.Fatalf("TargetValue = %q, %v", got, err)
	}
	for _, v := range []string{"file:///C:/x.exe", "calc.exe", " https://example.com", "https://example.com/a b", ""} {
		if got, err := d.TargetValue(map[string]string{"url": v}); err == nil {
			t.Errorf("TargetValue(%q) = %q, want an error", v, got)
		}
	}
	// A fixed target is returned as it is.
	fixed := Definition{Kind: KindOpen, Target: "notepad.exe"}
	if got, err := fixed.TargetValue(nil); err != nil || got != "notepad.exe" {
		t.Fatalf("fixed TargetValue = %q, %v", got, err)
	}
}

func TestURLParamIsOnlyEverAWholeOpenTarget(t *testing.T) {
	link := []Param{{Name: "url", Type: ParamURL}}
	bad := map[string]Definition{
		"url as an open argument":   {Name: "o", Kind: KindOpen, Target: "chrome.exe", Args: []string{"{url}"}, Params: link, TimeoutSeconds: 5},
		"url as a script argument":  {Name: "s", Kind: KindScript, Shell: "bash", Script: "echo $1", Args: []string{"{url}"}, Params: link, TimeoutSeconds: 5},
		"link with arguments":       {Name: "o", Kind: KindOpen, Target: "{url}", Args: []string{"--flag"}, Params: link, TimeoutSeconds: 5},
		"link with a second param":  {Name: "o", Kind: KindOpen, Target: "{url}", Params: append([]Param{{Name: "n", Type: ParamInt, Max: 5}}, link...), TimeoutSeconds: 5},
		"target of an int param":    {Name: "o", Kind: KindOpen, Target: "{n}", Params: []Param{{Name: "n", Type: ParamInt, Max: 5}}, TimeoutSeconds: 5},
		"target of an enum param":   {Name: "o", Kind: KindOpen, Target: "{app}", Params: []Param{{Name: "app", Type: ParamEnum, Options: []string{"calc.exe"}}}, TimeoutSeconds: 5},
		"target without its param":  {Name: "o", Kind: KindOpen, Target: "{url}", TimeoutSeconds: 5},
		"placeholder inside target": {Name: "o", Kind: KindOpen, Target: "https://example.com/{url}", Params: link, TimeoutSeconds: 5},
		"unused url param":          {Name: "o", Kind: KindOpen, Target: "notepad.exe", Params: link, TimeoutSeconds: 5},
		"url param with a range":    {Name: "o", Kind: KindOpen, Target: "{url}", Params: []Param{{Name: "url", Type: ParamURL, Max: 3}}, TimeoutSeconds: 5},
		"url param with options":    {Name: "o", Kind: KindOpen, Target: "{url}", Params: []Param{{Name: "url", Type: ParamURL, Options: []string{"a"}}}, TimeoutSeconds: 5},
		"url as the volume level":   {Name: "v", Kind: KindVolume, Mode: VolumeSet, Level: "{url}", Params: link, TimeoutSeconds: 5},
	}
	for name, d := range bad {
		if err := d.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestURLParamParsesAndFormats(t *testing.T) {
	params, err := ParseParams("url url\n")
	if err != nil || len(params) != 1 || params[0].Name != "url" || params[0].Type != ParamURL {
		t.Fatalf("ParseParams = %+v, %v", params, err)
	}
	if got := FormatParams(params); got != "url url" {
		t.Fatalf("FormatParams = %q", got)
	}
	if _, err := ParseParams("url url extra"); err == nil {
		t.Error("\"url url extra\" accepted")
	}
}

func TestOpenLinkPresetIsOffered(t *testing.T) {
	p, ok := PresetByID("open.link")
	if !ok || !SameBehavior(p.Def, OpenLinkPreset.Def) {
		t.Fatalf("open.link preset = %+v, %v", p, ok)
	}
}
