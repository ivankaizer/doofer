//go:build linux

package agent

import (
	"context"
	"fmt"
	"image"
	_ "image/png" // the tools write PNG
	"os"
	"path/filepath"
)

// linuxScreenshot takes the screen with the first tool the session has:
// grim on Wayland, then gnome-screenshot, scrot, or ImageMagick's import on
// X11. The PNG it writes is scaled and re-encoded like the Windows capture.
// The tools have no portable notion of the main monitor, so "main only"
// also takes the whole screen here; the output says which tool took it.
func (e *Executor) linuxScreenshot(mainOnly bool) (plan, error) {
	_ = mainOnly
	type tool struct {
		name string
		args func(out string) []string
	}
	var tools []tool
	if e.getenv("WAYLAND_DISPLAY") != "" {
		tools = append(tools, tool{"grim", func(out string) []string { return []string{out} }})
	}
	if e.getenv("DISPLAY") != "" || e.getenv("WAYLAND_DISPLAY") != "" {
		tools = append(tools,
			tool{"gnome-screenshot", func(out string) []string { return []string{"-f", out} }},
			tool{"scrot", func(out string) []string { return []string{"--overwrite", out} }},
			tool{"import", func(out string) []string { return []string{"-window", "root", out} }},
		)
	}
	if len(tools) == 0 {
		return plan{}, fmt.Errorf("no graphical session to take a screenshot of (neither DISPLAY nor WAYLAND_DISPLAY is set)")
	}
	for _, t := range tools {
		path, err := e.lookPath(t.name)
		if err != nil {
			continue
		}
		args := t.args
		return plan{Shot: func(ctx context.Context) (string, []byte, error) {
			dir, err := os.MkdirTemp("", "doofer-shot-")
			if err != nil {
				return "", nil, err
			}
			defer os.RemoveAll(dir)
			out := filepath.Join(dir, "shot.png")
			var buf tailBuffer
			if _, err := e.runCommand(ctx, append([]string{path}, args(out)...), &buf); err != nil {
				return buf.String(), nil, fmt.Errorf("%s failed: %w", filepath.Base(path), err)
			}
			f, err := os.Open(out)
			if err != nil {
				return "", nil, fmt.Errorf("%s wrote no image: %w", filepath.Base(path), err)
			}
			defer f.Close()
			img, _, err := image.Decode(f)
			if err != nil {
				return "", nil, fmt.Errorf("read the screenshot: %w", err)
			}
			jpeg, sent, err := encodeShot(img, maxShotBytes)
			if err != nil {
				return "", nil, err
			}
			size := img.Bounds().Size()
			return fmt.Sprintf("Screenshot %d×%d (sent %d×%d, %d KB) with %s", size.X, size.Y, sent.X, sent.Y, len(jpeg)>>10, filepath.Base(path)), jpeg, nil
		}}, nil
	}
	return plan{}, fmt.Errorf("no screenshot tool is installed (grim, gnome-screenshot, scrot or ImageMagick's import)")
}
