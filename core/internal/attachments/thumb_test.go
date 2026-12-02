package attachments

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func decodeSize(t *testing.T, data []byte) (format string, w, h int) {
	t.Helper()
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return format, cfg.Width, cfg.Height
}

func TestThumbnail(t *testing.T) {
	grey := color.NRGBA{128, 128, 128, 255}
	for name, tc := range map[string]struct {
		mime      string
		w, h      int
		format    string
		tw, th    int
		wantMime  string
		unchanged bool
	}{
		"wide PNG":     {mime: "image/png", w: 1024, h: 512, format: "png", tw: 512, th: 256, wantMime: "image/png"},
		"tall JPEG":    {mime: "image/jpeg", w: 400, h: 1600, format: "jpeg", tw: 128, th: 512, wantMime: "image/jpeg"},
		"a thin strip": {mime: "image/png", w: 1000, h: 1, format: "png", tw: 512, th: 1, wantMime: "image/png"},
		"small enough": {mime: "image/png", w: 300, h: 200, format: "png", tw: 300, th: 200, wantMime: "image/png", unchanged: true},
	} {
		t.Run(name, func(t *testing.T) {
			data := encodeImage(t, tc.mime, tc.w, tc.h, grey)
			mime, got, err := thumbnail(tc.mime, data, ThumbSide)
			if err != nil || mime != tc.wantMime {
				t.Fatalf("thumbnail = %q, %v", mime, err)
			}
			if tc.unchanged {
				if !bytes.Equal(got, data) {
					t.Fatal("bytes changed")
				}
				return
			}
			if f, w, h := decodeSize(t, got); f != tc.format || w != tc.tw || h != tc.th {
				t.Fatalf("got %s %d x %d, want %s %d x %d", f, w, h, tc.format, tc.tw, tc.th)
			}
		})
	}
}

func TestThumbnailKeepsASolidColour(t *testing.T) {
	data := encodeImage(t, "image/png", 1000, 700, color.NRGBA{200, 40, 40, 255})
	_, got, err := thumbnail("image/png", data, ThumbSide)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(got))
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	for _, p := range []image.Point{{0, 0}, {b.Dx() / 2, b.Dy() / 2}, {b.Dx() - 1, b.Dy() - 1}} {
		c := color.NRGBAModel.Convert(img.At(p.X, p.Y)).(color.NRGBA)
		for i, pair := range [][2]uint8{{c.R, 200}, {c.G, 40}, {c.B, 40}, {c.A, 255}} {
			if d := int(pair[0]) - int(pair[1]); d < -1 || d > 1 {
				t.Errorf("at %v channel %d = %d, want %d ±1", p, i, pair[0], pair[1])
			}
		}
	}
}

func TestThumbnailKeepsTransparency(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 1024, 100))
	for y := 0; y < 100; y++ {
		for x := 512; x < 1024; x++ {
			src.SetNRGBA(x, y, color.NRGBA{10, 20, 30, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	_, got, err := thumbnail("image/png", buf.Bytes(), ThumbSide)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(got))
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	left := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
	right := color.NRGBAModel.Convert(img.At(b.Dx()-1, 0)).(color.NRGBA)
	if left.A != 0 || right.A != 255 {
		t.Fatalf("alpha left %d right %d", left.A, right.A)
	}
}

func TestThumbnailOfGarbageIsAnError(t *testing.T) {
	if _, _, err := thumbnail("image/png", []byte("not an image"), ThumbSide); err == nil {
		t.Fatal("no error")
	}
}
