// Package transcode converts downloaded image assets to a publication
// format and caps their dimensions — used when archiving for a gallery
// that should receive scaled AVIF files instead of full originals.
package transcode

import (
	"bytes"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"strings"

	"github.com/gen2brain/avif"
	"github.com/rwcarlsen/goexif/exif"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Options configures the image transcode applied to archived assets.
type Options struct {
	// Format is the target image format. Only "avif" is supported;
	// anything else disables transcoding (files pass through unchanged).
	Format string
	// MaxDimension caps the longest edge in pixels; 0 disables scaling.
	// Images are only ever downscaled, never upscaled.
	MaxDimension int
	// Quality is the AVIF quality setting (0-100); <=0 uses the default.
	Quality int
	// Speed is the AVIF encoder speed (0-10, slower is smaller/better);
	// <=0 uses the default.
	Speed int
}

// Enabled reports whether transcoding is active.
func (o Options) Enabled() bool {
	return strings.EqualFold(o.Format, "avif")
}

// Reader transcodes the image content of src when enabled and decodable.
// On any decode/encode failure — including videos and formats without a
// Go decoder (HEIC, RAW, animated GIF) — the original bytes are returned
// unchanged so nothing is ever lost. The returned extension replaces the
// file's original extension on transcode, "" otherwise.
func Reader(o Options, src io.Reader) (io.Reader, string, error) {
	if !o.Enabled() {
		return src, "", nil
	}
	buf, err := io.ReadAll(src)
	if err != nil {
		return nil, "", err
	}
	img, format, err := image.Decode(bytes.NewReader(buf))
	if err != nil || format == "gif" {
		return bytes.NewReader(buf), "", nil
	}
	img = applyOrientation(img, buf)
	img = scaleDown(img, o.MaxDimension)

	var out bytes.Buffer
	err = avif.Encode(&out, img, avif.Options{
		Quality: o.Quality,
		Speed:   o.Speed,
	})
	if err != nil {
		return bytes.NewReader(buf), "", nil
	}
	return &out, ".avif", nil
}

// scaleDown returns img unchanged unless its longest edge exceeds maxDim.
func scaleDown(img image.Image, maxDim int) image.Image {
	if maxDim <= 0 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	longest := max(w, h)
	if longest <= maxDim {
		return img
	}
	ratio := float64(maxDim) / float64(longest)
	nw := max(1, int(float64(w)*ratio+0.5))
	nh := max(1, int(float64(h)*ratio+0.5))
	dst := image.NewNRGBA(image.Rect(0, 0, nw, nh))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)
	return dst
}

// applyOrientation reads the EXIF orientation tag from the source bytes
// (JPEG only — goexif can't parse other containers) and returns the image
// in display orientation.
func applyOrientation(img image.Image, buf []byte) image.Image {
	tag, err := exif.Decode(bytes.NewReader(buf))
	if err != nil {
		return img
	}
	t, err := tag.Get(exif.Orientation)
	if err != nil {
		return img
	}
	o, err := t.Int(0)
	if err != nil {
		return img
	}
	switch o {
	case 2:
		return flipH(img)
	case 3:
		return rot180(img)
	case 4:
		return flipV(img)
	case 5:
		return diagTranspose(img)
	case 6:
		return rot90cw(img)
	case 7:
		return transverse(img)
	case 8:
		return rot270cw(img)
	default:
		return img
	}
}

// flipH mirrors left-right.
func flipH(img image.Image) image.Image {
	b := img.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			dst.Set(x, y, img.At(b.Min.X+b.Dx()-1-x, b.Min.Y+y))
		}
	}
	return dst
}

// flipV mirrors top-bottom.
func flipV(img image.Image) image.Image {
	b := img.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			dst.Set(x, y, img.At(b.Min.X+x, b.Min.Y+b.Dy()-1-y))
		}
	}
	return dst
}

// rot180 rotates 180°.
func rot180(img image.Image) image.Image {
	return flipH(flipV(img))
}

// diagTranspose flips across the top-left to bottom-right diagonal:
// dst(x,y) = src(y,x).
func diagTranspose(img image.Image) image.Image {
	b := img.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dy(), b.Dx()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			dst.Set(y, x, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}

// rot90cw rotates 90° clockwise: src(sx,sy) -> dst(h-1-sy, sx).
func rot90cw(img image.Image) image.Image {
	b := img.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dy(), b.Dx()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			dst.Set(b.Dy()-1-y, x, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}

// rot270cw rotates 270° clockwise: src(sx,sy) -> dst(sy, w-1-sx).
func rot270cw(img image.Image) image.Image {
	b := img.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dy(), b.Dx()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			dst.Set(y, b.Dx()-1-x, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}

// transverse flips across the top-right to bottom-left diagonal:
// dst(x,y) = src(w-1-y, h-1-x).
func transverse(img image.Image) image.Image {
	b := img.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dy(), b.Dx()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			dst.Set(b.Dy()-1-y, b.Dx()-1-x, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}
