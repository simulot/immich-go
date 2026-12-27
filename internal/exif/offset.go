package exif

import (
	"bytes"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/rwcarlsen/goexif/exif"
	"github.com/rwcarlsen/goexif/tiff"
)

// Exif 2.31 offset tags, unknown to goexif
const (
	OffsetTime          exif.FieldName = "OffsetTime"
	OffsetTimeOriginal  exif.FieldName = "OffsetTimeOriginal"
	OffsetTimeDigitized exif.FieldName = "OffsetTimeDigitized"
)

var offsetFields = map[uint16]exif.FieldName{
	0x9010: OffsetTime,
	0x9011: OffsetTimeOriginal,
	0x9012: OffsetTimeDigitized,
}

// loadOffsetTags isn't a registered goexif parser, as those stop running after one fails, as on a bad GPS block.
func loadOffsetTags(x *exif.Exif) {
	tag, err := x.Get(exif.ExifIFDPointer)
	if err != nil {
		return
	}
	offset, err := tag.Int64(0)
	if err != nil {
		return
	}
	r := bytes.NewReader(x.Raw)
	if _, err = r.Seek(offset, io.SeekStart); err != nil {
		return
	}
	dir, _, err := tiff.DecodeDir(r, x.Tiff.Order)
	if err != nil {
		return
	}
	x.LoadTags(dir, offsetFields, false)
}

// parseExifOffset parses an offset tag ("+11:00"); nil when it's blank or invalid.
func parseExifOffset(s string) *time.Location {
	s = strings.TrimSpace(s)
	if len(s) != 6 || (s[0] != '+' && s[0] != '-') || s[3] != ':' {
		return nil
	}
	h, err1 := strconv.Atoi(s[1:3])
	m, err2 := strconv.Atoi(s[4:6])
	if err1 != nil || err2 != nil || h > 14 || m > 59 {
		return nil
	}
	secs := (h*60 + m) * 60
	if s[0] == '-' {
		secs = -secs
	}
	return time.FixedZone(s, secs)
}
