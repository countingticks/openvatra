package attachments

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
)

// ThumbSide is the longest side of a thumbnail, in pixels.
const ThumbSide = 512

// jpegQuality is the quality of a JPEG thumbnail.
const jpegQuality = 85

// thumbnail scales an image down so its long side is side, and returns it in its own format. An image that is small
// enough already comes back as the input bytes.
func thumbnail(mime string, data []byte, side int) (string, []byte, error) {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", nil, fmt.Errorf("thumbnail: %w", err)
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= side && h <= side {
		return mime, data, nil
	}
	tw, th := side, side
	if w >= h {
		th = max(1, int(math.Round(float64(h)*float64(side)/float64(w))))
	} else {
		tw = max(1, int(math.Round(float64(w)*float64(side)/float64(h))))
	}
	dst := areaAverage(src, tw, th)

	var buf bytes.Buffer
	switch mime {
	case mimeJPEG:
		err = jpeg.Encode(&buf, dst, &jpeg.Options{Quality: jpegQuality})
	default:
		mime = mimePNG
		err = png.Encode(&buf, dst)
	}
	if err != nil {
		return "", nil, fmt.Errorf("thumbnail: %w", err)
	}
	return mime, buf.Bytes(), nil
}

// areaAverage makes each target pixel the average of the source pixels its box covers, partly covered edge pixels
// weighted by their coverage. Channels are averaged as stored (non-premultiplied), alpha included.
func areaAverage(src image.Image, tw, th int) *image.NRGBA {
	b := src.Bounds()
	nr := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(nr, nr.Bounds(), src, b.Min, draw.Src)
	sw, sh := float64(b.Dx()), float64(b.Dy())
	dst := image.NewNRGBA(image.Rect(0, 0, tw, th))
	for ty := 0; ty < th; ty++ {
		y0, y1 := float64(ty)*sh/float64(th), float64(ty+1)*sh/float64(th)
		for tx := 0; tx < tw; tx++ {
			x0, x1 := float64(tx)*sw/float64(tw), float64(tx+1)*sw/float64(tw)
			var sum [4]float64
			var total float64
			for y := int(y0); y < b.Dy() && float64(y) < y1; y++ {
				wy := math.Min(float64(y+1), y1) - math.Max(float64(y), y0)
				for x := int(x0); x < b.Dx() && float64(x) < x1; x++ {
					wgt := wy * (math.Min(float64(x+1), x1) - math.Max(float64(x), x0))
					i := nr.PixOffset(x, y)
					for c := 0; c < 4; c++ {
						sum[c] += float64(nr.Pix[i+c]) * wgt
					}
					total += wgt
				}
			}
			o := dst.PixOffset(tx, ty)
			for c := 0; c < 4; c++ {
				dst.Pix[o+c] = uint8(math.Round(sum[c] / total))
			}
		}
	}
	return dst
}
