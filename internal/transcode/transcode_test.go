package transcode

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/gif"
	"image/png"
	"io"
	"testing"
)

var testOpts = Options{Format: "avif", Quality: 50, Speed: 10}

// testImage returns a WxH image where every pixel has a distinct color,
// so orientation transforms can be verified pixel-exactly.
func testImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x*40 + 10), G: uint8(y*50 + 20), B: uint8(x + y*7), A: 255})
		}
	}
	return img
}

// exifApp1 builds a minimal APP1 Exif segment carrying only the given
// orientation value (little-endian TIFF, one SHORT IFD entry).
func exifApp1(orientation uint16) []byte {
	tiff := bytes.NewBufferString("Exif\x00\x00")
	tiff.WriteString("II")
	binary.Write(tiff, binary.LittleEndian, uint16(0x2A))
	binary.Write(tiff, binary.LittleEndian, uint32(8)) // IFD offset
	binary.Write(tiff, binary.LittleEndian, uint16(1)) // 1 entry
	binary.Write(tiff, binary.LittleEndian, uint16(0x0112))
	binary.Write(tiff, binary.LittleEndian, uint16(3)) // SHORT
	binary.Write(tiff, binary.LittleEndian, uint32(1))
	binary.Write(tiff, binary.LittleEndian, uint32(orientation))
	binary.Write(tiff, binary.LittleEndian, uint32(0)) // next IFD
	return tiff.Bytes()
}

// jpegWithOrientation encodes img as JPEG and injects the EXIF APP1
// segment right after the SOI marker.
func jpegWithOrientation(t *testing.T, img image.Image, orientation uint16) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	raw := buf.Bytes()
	if raw[0] != 0xFF || raw[1] != 0xD8 {
		t.Fatal("jpeg output missing SOI")
	}
	app1 := exifApp1(orientation)
	l := uint16(len(app1) + 2)
	out := append([]byte{0xFF, 0xD8, 0xFF, 0xE1, byte(l >> 8), byte(l)}, app1...)
	return append(out, raw[2:]...)
}

func TestEnabled(t *testing.T) {
	for _, tc := range []struct {
		format string
		want   bool
	}{
		{"avif", true}, {"AVIF", true}, {"Avif", true},
		{"", false}, {"jpeg", false}, {"webp", false},
	} {
		if got := (Options{Format: tc.format}).Enabled(); got != tc.want {
			t.Errorf("Format %q: Enabled() = %v, want %v", tc.format, got, tc.want)
		}
	}
}

func TestReaderPassthroughWhenDisabled(t *testing.T) {
	src := bytes.NewReader([]byte("not an image"))
	r, ext, err := Reader(Options{Format: ""}, src)
	if err != nil {
		t.Fatalf("Reader: %v", err)
	}
	if ext != "" {
		t.Errorf("ext = %q, want empty", ext)
	}
	if got, _ := io.ReadAll(r); string(got) != "not an image" {
		t.Error("disabled transcode must return source bytes unchanged")
	}
}

func TestReaderPassthroughUndecodable(t *testing.T) {
	garbage := []byte("this is not a decodable image payload")
	r, ext, err := Reader(testOpts, bytes.NewReader(garbage))
	if err != nil {
		t.Fatalf("Reader: %v", err)
	}
	if ext != "" {
		t.Errorf("ext = %q, want empty (passthrough)", ext)
	}
	if got, _ := io.ReadAll(r); !bytes.Equal(got, garbage) {
		t.Error("undecodable input must pass through unchanged")
	}
}

func TestReaderPassthroughGIF(t *testing.T) {
	var buf bytes.Buffer
	if err := gif.Encode(&buf, testImage(8, 6), nil); err != nil {
		t.Fatalf("gif.Encode: %v", err)
	}
	r, ext, err := Reader(testOpts, bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("Reader: %v", err)
	}
	if ext != "" {
		t.Errorf("ext = %q, want empty (GIF passthrough)", ext)
	}
	if got, _ := io.ReadAll(r); !bytes.Equal(got, buf.Bytes()) {
		t.Error("GIF must pass through unchanged")
	}
}

func TestReaderTranscodesJPEGAndPNG(t *testing.T) {
	for _, format := range []string{"jpeg", "png"} {
		var buf bytes.Buffer
		var err error
		if format == "jpeg" {
			err = jpeg.Encode(&buf, testImage(64, 48), &jpeg.Options{Quality: 90})
		} else {
			err = png.Encode(&buf, testImage(64, 48))
		}
		if err != nil {
			t.Fatalf("%s encode: %v", format, err)
		}
		r, ext, err := Reader(testOpts, &buf)
		if err != nil {
			t.Fatalf("%s: Reader: %v", format, err)
		}
		if ext != ".avif" {
			t.Fatalf("%s: ext = %q, want .avif", format, ext)
		}
		out, _ := io.ReadAll(r)
		img, decFmt, err := image.Decode(bytes.NewReader(out))
		if err != nil {
			t.Fatalf("%s: output not decodable as AVIF: %v", format, err)
		}
		if decFmt != "avif" {
			t.Errorf("%s: decoded format = %q, want avif", format, decFmt)
		}
		b := img.Bounds()
		if b.Dx() != 64 || b.Dy() != 48 {
			t.Errorf("%s: bounds = %dx%d, want 64x48", format, b.Dx(), b.Dy())
		}
	}
}

func TestReaderAppliesOrientation(t *testing.T) {
	// 2x3 image; orientation 6 (rot90cw) must swap dimensions.
	src := testImage(2, 3)
	data := jpegWithOrientation(t, src, 6)
	r, ext, err := Reader(testOpts, bytes.NewReader(data))
	if err != nil || ext != ".avif" {
		t.Fatalf("Reader: ext=%q err=%v", ext, err)
	}
	out, _ := io.ReadAll(r)
	img, _, err := image.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 3 || b.Dy() != 2 {
		t.Fatalf("orientation 6: bounds = %dx%d, want 3x2", b.Dx(), b.Dy())
	}
	// dims prove the rotation was applied; exact pixel mapping is covered
	// losslessly in TestApplyOrientationAllValues (a JPEG->AVIF round trip
	// on a 2x3 image subsamples too aggressively for pixel checks).
}

func TestApplyOrientationAllValues(t *testing.T) {
	src := testImage(2, 3) // w=2 h=3
	for _, tc := range []struct {
		o        uint16
		w, h     int    // expected dst dims
		dx, dy   int    // dst pixel to compare
		sx, sy   int    // expected src pixel
	}{
		{1, 2, 3, 0, 0, 0, 0},
		{2, 2, 3, 0, 0, 1, 0},   // flipH: dst(0,0)=src(w-1,0)
		{3, 2, 3, 0, 0, 1, 2},   // rot180: dst(0,0)=src(w-1,h-1)
		{4, 2, 3, 0, 0, 0, 2},   // flipV: dst(0,0)=src(0,h-1)
		{5, 3, 2, 1, 0, 0, 1},   // transpose: dst(1,0)=src(0,1)
		{6, 3, 2, 0, 0, 0, 2},   // rot90cw: dst(0,0)=src(0,h-1)
		{7, 3, 2, 0, 0, 1, 2},   // transverse: dst(0,0)=src(w-1,h-1)
		{8, 3, 2, 0, 0, 1, 0},   // rot270cw: dst(0,0)=src(w-1,0)
	} {
		got := applyOrientation(src, exifApp1(tc.o))
		if b := got.Bounds(); b.Dx() != tc.w || b.Dy() != tc.h {
			t.Errorf("orientation %d: dims = %dx%d, want %dx%d", tc.o, b.Dx(), b.Dy(), tc.w, tc.h)
		}
		if g, w := got.At(tc.dx, tc.dy), src.At(tc.sx, tc.sy); !colorsClose(g, w) {
			t.Errorf("orientation %d: dst(%d,%d) = %v, want ~%v (src(%d,%d))",
				tc.o, tc.dx, tc.dy, g, w, tc.sx, tc.sy)
		}
	}
}

func TestApplyOrientationNoEXIF(t *testing.T) {
	src := testImage(4, 4)
	// plain jpeg bytes have no EXIF orientation — image passes unchanged
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, src, nil); err != nil {
		t.Fatal(err)
	}
	img, _, _ := image.Decode(bytes.NewReader(buf.Bytes()))
	got := applyOrientation(img, buf.Bytes())
	if b := got.Bounds(); b.Dx() != 4 || b.Dy() != 4 {
		t.Errorf("no EXIF: dims changed to %dx%d", b.Dx(), b.Dy())
	}
}

func TestScaleDown(t *testing.T) {
	for _, tc := range []struct {
		name       string
		w, h, maxD int
		wantW      int
		wantH      int
	}{
		{"landscape capped", 4000, 2000, 2000, 2000, 1000},
		{"portrait capped", 2000, 4000, 2000, 1000, 2000},
		{"already small", 800, 600, 2000, 800, 600},
		{"exactly at cap", 2000, 1000, 2000, 2000, 1000},
		{"disabled zero", 4000, 2000, 0, 4000, 2000},
		{"odd ratio", 3000, 1000, 1024, 1024, 341},
	} {
		got := scaleDown(testImage(tc.w, tc.h), tc.maxD)
		if b := got.Bounds(); b.Dx() != tc.wantW || b.Dy() != tc.wantH {
			t.Errorf("%s: %dx%d -> %dx%d, want %dx%d",
				tc.name, tc.w, tc.h, b.Dx(), b.Dy(), tc.wantW, tc.wantH)
		}
	}
}

// colorsClose compares two colors allowing ±8 per channel (JPEG/AVIF
// chroma subsampling and lossy encode shift values slightly).
func colorsClose(a, b color.Color) bool {
	ra, ga, ba, aa := a.RGBA()
	rb, gb, bb, ab := b.RGBA()
	diff := func(x, y uint32) bool { d := int(x) - int(y); return d < -2048 || d > 2048 }
	return !(diff(ra, rb) || diff(ga, gb) || diff(ba, bb) || diff(aa, ab))
}
