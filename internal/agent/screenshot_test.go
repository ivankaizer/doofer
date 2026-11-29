package agent

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"math/rand"
	"strings"
	"testing"
)

func TestFitSizeKeepsAspectAndNeverEnlarges(t *testing.T) {
	for _, c := range []struct{ w, h, max, ww, wh int }{
		{1920, 1080, 2560, 1920, 1080},
		{5120, 1440, 2560, 2560, 720},
		{1440, 5120, 2560, 720, 2560},
		{3840, 2160, 2560, 2560, 1440},
		{10000, 1, 2560, 2560, 1},
	} {
		if w, h := fitSize(c.w, c.h, c.max); w != c.ww || h != c.wh {
			t.Errorf("fitSize(%d, %d, %d) = %d×%d, want %d×%d", c.w, c.h, c.max, w, h, c.ww, c.wh)
		}
	}
}

// noise is the worst case for JPEG: it does not compress.
func noise(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rand.New(rand.NewSource(1)).Read(img.Pix)
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 0xff
	}
	return img
}

func TestEncodeShotFitsTheBudget(t *testing.T) {
	img := noise(1200, 800)
	const budget = 100 << 10
	data, sent, err := encodeShot(img, budget)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > budget {
		t.Fatalf("encoded %d bytes, budget %d", len(data), budget)
	}
	if sent.X >= 1200 || sent.Y >= 800 {
		t.Fatalf("noise should have been scaled down to fit, sent %v", sent)
	}
	got, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("not a JPEG: %v", err)
	}
	if got.Width != sent.X || got.Height != sent.Y {
		t.Fatalf("decoded %d×%d, reported %v", got.Width, got.Height, sent)
	}
}

func TestEncodeShotKeepsSizeWhenItFits(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 640, 360))
	for i := range img.Pix {
		img.Pix[i] = 0x80
	}
	_, sent, err := encodeShot(img, maxShotBytes)
	if err != nil {
		t.Fatal(err)
	}
	if sent != image.Pt(640, 360) {
		t.Fatalf("sent %v, want the full 640×360", sent)
	}
}

func TestHalveAverages(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{200, 0, 0, 255})
	img.Set(1, 0, color.RGBA{0, 0, 0, 255})
	img.Set(0, 1, color.RGBA{200, 0, 0, 255})
	img.Set(1, 1, color.RGBA{0, 0, 0, 255})
	got := halve(img)
	if got.Bounds().Size() != image.Pt(1, 1) {
		t.Fatalf("size %v", got.Bounds().Size())
	}
	if c := got.RGBAAt(0, 0); c.R < 99 || c.R > 101 || c.G != 0 || c.A != 255 {
		t.Fatalf("average = %v, want about {100 0 0 255}", c)
	}
}

func TestAllBlack(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 0xff
	}
	if !allBlack(img) {
		t.Fatal("an opaque black image is all black")
	}
	img.Set(3, 3, color.RGBA{1, 0, 0, 255})
	if allBlack(img) {
		t.Fatal("one non-black pixel")
	}
}

func TestDescribeShot(t *testing.T) {
	got := describeShot(false, 2, image.Pt(5120, 1440), image.Pt(2560, 720), 300<<10, false)
	if got != "Screenshot of 2 monitors, 5120×1440 (sent at 2560×720), 300 KB." {
		t.Errorf("got %q", got)
	}
	got = describeShot(true, 2, image.Pt(1920, 1080), image.Pt(1920, 1080), 1, true)
	if !strings.HasPrefix(got, "Screenshot of the main monitor, 1920×1080, 1 KB.") || !strings.Contains(got, "all black") {
		t.Errorf("got %q", got)
	}
}

func TestExecuteReturnsTheScreenshot(t *testing.T) {
	e := &Executor{}
	res := e.Execute(context.Background(), plan{Shot: func(context.Context) (string, []byte, error) {
		return "Screenshot", []byte{0xff, 0xd8}, nil
	}})
	if !res.OK || res.Output != "Screenshot" || !bytes.Equal(res.Image, []byte{0xff, 0xd8}) {
		t.Fatalf("result %+v", res)
	}
	res = e.Execute(context.Background(), plan{Shot: func(context.Context) (string, []byte, error) {
		return "", nil, errScreenHidden
	}})
	if res.OK || res.Image != nil || !strings.Contains(res.Err, "locked") {
		t.Fatalf("a hidden screen must fail with a clear reason, got %+v", res)
	}
}
