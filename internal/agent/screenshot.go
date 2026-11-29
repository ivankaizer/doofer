package agent

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
)

// Screenshots are sent as JPEG (the standard library has no WebP encoder),
// scaled so the longer side is at most maxShotSide, and re-encoded at lower
// quality, then smaller, until they fit in maxShotBytes. The server accepts
// up to 1.5 MiB.
const (
	maxShotSide  = 2560
	maxShotBytes = 1 << 20
)

var shotQualities = []int{80, 65, 50, 35}

// errScreenHidden is what a run reports when Windows won't let a normal
// user's process see the screen: the agent never runs as administrator or
// SYSTEM, so it can't capture the lock screen or the secure desktop.
const errScreenHidden = shotError("Windows doesn't let the agent see the screen right now: " +
	"the PC is locked, showing a UAC prompt or the sign-in screen, or the session is disconnected. " +
	"Nothing was captured.")

// shotError is a sentence shown as-is on the phone.
type shotError string

func (e shotError) Error() string { return string(e) }

// fitSize scales w×h down (never up) so neither side exceeds max, keeping
// the aspect ratio.
func fitSize(w, h, max int) (int, int) {
	if w <= max && h <= max {
		return w, h
	}
	if w >= h {
		return max, imax(1, h*max/w)
	}
	return imax(1, w*max/h), max
}

func imax(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// encodeShot encodes img as a JPEG of at most maxBytes, lowering the
// quality first and then halving the size. It returns the size it sent.
func encodeShot(img image.Image, maxBytes int) ([]byte, image.Point, error) {
	for {
		var buf bytes.Buffer
		for _, q := range shotQualities {
			buf.Reset()
			if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: q}); err != nil {
				return nil, image.Point{}, fmt.Errorf("could not encode the screenshot: %w", err)
			}
			if buf.Len() <= maxBytes {
				return buf.Bytes(), img.Bounds().Size(), nil
			}
		}
		b := img.Bounds()
		if b.Dx() < 64 || b.Dy() < 64 {
			return nil, image.Point{}, errors.New("the screenshot is too large to send")
		}
		img = halve(img)
	}
}

// halve scales an image to half its size by averaging 2×2 blocks.
func halve(src image.Image) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx()/2, b.Dy()/2
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r, g, bl uint32
			for dy := 0; dy < 2; dy++ {
				for dx := 0; dx < 2; dx++ {
					cr, cg, cb, _ := src.At(b.Min.X+2*x+dx, b.Min.Y+2*y+dy).RGBA()
					r, g, bl = r+cr, g+cg, bl+cb
				}
			}
			i := dst.PixOffset(x, y)
			dst.Pix[i+0] = uint8(r >> 10)
			dst.Pix[i+1] = uint8(g >> 10)
			dst.Pix[i+2] = uint8(bl >> 10)
			dst.Pix[i+3] = 0xff
		}
	}
	return dst
}

// allBlack reports whether every pixel is black, which usually means
// Windows handed over a blank image rather than the screen.
func allBlack(img *image.RGBA) bool {
	for i := 0; i+3 < len(img.Pix); i += 4 {
		if img.Pix[i] != 0 || img.Pix[i+1] != 0 || img.Pix[i+2] != 0 {
			return false
		}
	}
	return true
}

// describeShot is the text that goes with a screenshot: what was captured,
// its size on the PC and as sent.
func describeShot(mainOnly bool, monitors int, src, sent image.Point, bytes int, black bool) string {
	what := "the screen"
	switch {
	case mainOnly:
		what = "the main monitor"
	case monitors > 1:
		what = fmt.Sprintf("%d monitors", monitors)
	}
	s := fmt.Sprintf("Screenshot of %s, %d×%d", what, src.X, src.Y)
	if sent != src {
		s += fmt.Sprintf(" (sent at %d×%d)", sent.X, sent.Y)
	}
	s += fmt.Sprintf(", %d KB.", (bytes+1023)/1024)
	if black {
		s += " The image is all black: the display may be showing protected video, or Windows withheld the screen."
	}
	return s
}
