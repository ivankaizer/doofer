package action

import "testing"

func TestPresetsAreValid(t *testing.T) {
	seen := map[string]bool{}
	for _, g := range PresetGroups {
		if n := len(g.Presets); n < 2 || n > 5 {
			t.Errorf("tab %s has %d presets, want 2 to 5", g.Kind, n)
		}
		for _, p := range g.Presets {
			if seen[p.ID] {
				t.Errorf("preset id %q is used twice", p.ID)
			}
			seen[p.ID] = true
			if p.Def.Kind != g.Kind {
				t.Errorf("preset %s is a %s action in the %s tab", p.ID, p.Def.Kind, g.Kind)
			}
			if err := p.Def.Validate(); err != nil {
				t.Errorf("preset %s: %v", p.ID, err)
			}
			if got, ok := PresetByID(p.ID); !ok || got.Def.Name != p.Def.Name {
				t.Errorf("PresetByID(%q) = %v, %v", p.ID, got, ok)
			}
		}
	}
	if _, ok := PresetByID("nope"); ok {
		t.Error("PresetByID found an unknown id")
	}
}

func TestSameBehaviorIgnoresNameAndIdentity(t *testing.T) {
	p, _ := PresetByID("volume.set")
	d := p.Def
	d.Name, d.ActionID, d.Version, d.TimeoutSeconds = "Loudness", 7, 3, 90
	if !SameBehavior(p.Def, d) {
		t.Error("a renamed copy should count as the same preset")
	}
	d.Params = []Param{{Name: "level", Type: ParamInt, Min: 0, Max: 50}}
	if SameBehavior(p.Def, d) {
		t.Error("a different range is a different action")
	}
}
