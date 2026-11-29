//go:build windows

package agent

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"testing"
)

// TestScreenshotOnWindows takes a real screenshot where there is a desktop
// to capture (the CI runner usually has one) and checks it is a JPEG within
// the limits. Without a visible desktop it must fail with the clear message.
func TestScreenshotOnWindows(t *testing.T) {
	for _, mainOnly := range []bool{false, true} {
		text, data, err := screenshotPlan(mainOnly).Shot(context.Background())
		if errors.Is(err, errScreenHidden) {
			t.Skipf("no visible desktop here: %v", err)
		}
		if err != nil {
			t.Fatalf("mainOnly=%v: %v", mainOnly, err)
		}
		if len(data) == 0 || len(data) > maxShotBytes {
			t.Fatalf("mainOnly=%v: %d bytes", mainOnly, len(data))
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width > maxShotSide || cfg.Height > maxShotSide {
			t.Fatalf("mainOnly=%v: %v, %d×%d", mainOnly, err, cfg.Width, cfg.Height)
		}
		t.Logf("mainOnly=%v: %s", mainOnly, text)
	}
}
