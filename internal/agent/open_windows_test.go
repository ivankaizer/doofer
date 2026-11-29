//go:build windows

package agent

import "testing"

// The Windows plan takes the link from TargetValue, which accepts only the
// normalized http(s) address. Nothing is opened here: plans are not run.
func TestOpenLinkPlanOnWindows(t *testing.T) {
	e := &Executor{DataDir: t.TempDir()}
	def := openLinkDef(9)
	if p, err := e.Plan(def, map[string]string{"url": "https://example.com/a%20b"}); err != nil || p.Func == nil {
		t.Fatalf("plan for a web address: %+v, %v", p, err)
	}
	for _, v := range []string{"file:///C:/Windows/System32/calc.exe", "calc.exe", "https://example.com/a b", ""} {
		if _, err := e.Plan(def, map[string]string{"url": v}); err == nil {
			t.Errorf("plan for %q: no error", v)
		}
	}
}
