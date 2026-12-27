package exif

/*
	Read metadata from a file not using exiftool.

	TODO: Use sync.Pool for buffers
*/
import (
	"bytes"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/rwcarlsen/goexif/exif"
	"github.com/simulot/immich-go/internal/assets"
)

// MetadataFromDirectRead read the file using GO package
func MetadataFromDirectRead(f io.Reader, name string, localTZ *time.Location) (*assets.Metadata, error) {
	ext := strings.ToLower(path.Ext(name))
	if ext == ".mp4" || ext == ".mov" {
		md, err := readMP4Metadata(f)
		if err != nil {
			return nil, fmt.Errorf("can't read metadata: %w", err)
		}
		return md, nil
	}
	x, err := decodeExif(f, ext)
	if err != nil {
		return nil, err
	}
	md, err := getExifMetadata(x, localTZ)
	if err != nil {
		return nil, fmt.Errorf("can't read metadata: %w", err)
	}
	return md, nil
}

// CaptureInfo holds the Exif fields used to choose a photo's time zone.
type CaptureInfo struct {
	DateTimeOriginal time.Time      // camera clock, in UTC when Offset is nil
	Offset           *time.Location // from OffsetTimeOriginal, OffsetTimeDigitized or OffsetTime
	Latitude         float64
	Longitude        float64
	GPSTime          time.Time // UTC time of the GPS fix, often older than the photo
}

// ReadCaptureInfo also reads what MetadataFromDirectRead drops: the offset tag and the time of the GPS fix.
func ReadCaptureInfo(f io.Reader, name string) (CaptureInfo, error) {
	var ci CaptureInfo
	x, err := decodeExif(f, strings.ToLower(path.Ext(name)))
	if err != nil {
		return ci, err
	}
	loadOffsetTags(x)
	for _, tag := range []exif.FieldName{OffsetTimeOriginal, OffsetTimeDigitized, OffsetTime} {
		if s, err := getTagSting(x, tag); err == nil {
			if ci.Offset = parseExifOffset(s); ci.Offset != nil {
				break
			}
		}
	}
	zone := ci.Offset
	if zone == nil {
		zone = time.UTC
	}
	if t, err := readDateTime(x, exif.DateTimeOriginal, exif.SubSecTimeOriginal, zone); err == nil {
		ci.DateTimeOriginal = t
	}
	if lat, lon, err := x.LatLong(); err == nil {
		ci.Latitude, ci.Longitude = lat, lon
	}
	ci.GPSTime = readGPSTime(x)
	return ci, nil
}

// readGPSTime combines GPSDateStamp and GPSTimeStamp; zero if either is missing or invalid.
func readGPSTime(x *exif.Exif) time.Time {
	date, err := getTagSting(x, exif.GPSDateStamp)
	if err != nil {
		return time.Time{}
	}
	day, err := time.Parse("2006:01:02", strings.TrimSpace(date))
	if err != nil {
		return time.Time{}
	}
	tag, err := x.Get(exif.GPSTimeStamp)
	if err != nil || tag.Count != 3 {
		return time.Time{}
	}
	var secs float64
	for i, unit := range []float64{3600, 60, 1} {
		num, den, err := tag.Rat2(i)
		if err != nil || den == 0 {
			return time.Time{}
		}
		secs += float64(num) / float64(den) * unit
	}
	return day.Add(time.Duration(secs * float64(time.Second)))
}

func decodeExif(f io.Reader, ext string) (*exif.Exif, error) {
	var x *exif.Exif
	var err error
	switch ext {
	case ".heic", ".heif":
		x, err = readHEIFExif(f)
	case ".jpg", ".jpeg", ".dng", ".cr2", ".arw", ".raf", ".nef":
		x, err = readExif(f)
	case ".cr3":
		x, err = readCR3Exif(f)
	default:
		return nil, fmt.Errorf("can't read metadata for this format '%s'", ext)
	}
	if err != nil {
		return nil, fmt.Errorf("can't read metadata: %w", err)
	}
	return x, nil
}

// readExif tries the start of the file, then the first Exif header found
func readExif(r io.Reader) (*exif.Exif, error) {
	// try to read the Exif data directly
	readBuffer := bytes.NewBuffer(make([]byte, searchBufferSize))
	r2 := io.TeeReader(r, readBuffer)
	x, err := exif.Decode(r2)
	if err == nil || !exif.IsCriticalError(err) {
		return x, nil
	}
	b := make([]byte, searchBufferSize)

	// search for the Exif header
	r, err = searchPattern(io.MultiReader(readBuffer, r), []byte("Exif\x00\x00"), b)
	if err == nil {
		x, err = exif.Decode(r)
		if err == nil || !exif.IsCriticalError(err) {
			return x, nil
		}
	}
	return nil, err
}

const searchBufferSize = 32 * 1024

func readHEIFExif(r io.Reader) (*exif.Exif, error) {
	b := make([]byte, searchBufferSize)
	r, err := searchPattern(r, []byte{0x45, 0x78, 0x69, 0x66, 0, 0, 0x4d, 0x4d}, b)
	if err != nil {
		return nil, err
	}

	filler := make([]byte, 6)
	_, err = r.Read(filler)
	if err != nil {
		return nil, err
	}
	x, err := exif.Decode(r)
	if err == nil || !exif.IsCriticalError(err) {
		return x, nil
	}
	return nil, err
}

// readMP4Metadata locate the mvhd atom and decode the date of capture
func readMP4Metadata(r io.Reader) (*assets.Metadata, error) {
	b := make([]byte, searchBufferSize)

	r, err := searchPattern(r, []byte{'m', 'v', 'h', 'd'}, b)
	if err != nil {
		return nil, err
	}
	atom, err := decodeMvhdAtom(r)
	if err != nil {
		return nil, err
	}
	t := atom.CreationTime
	if t.Year() < 2000 {
		t = atom.ModificationTime
	}
	if t.Year() < 2000 {
		t = time.Time{}
	}
	return &assets.Metadata{DateTaken: t}, nil
}

// readCR3Exif decodes the Exif in the CMT1 atom
func readCR3Exif(r io.Reader) (*exif.Exif, error) {
	b := make([]byte, searchBufferSize)

	r, err := searchPattern(r, []byte("CMT1"), b)
	if err != nil {
		return nil, err
	}

	filler := make([]byte, 4)
	_, err = r.Read(filler)
	if err != nil {
		return nil, err
	}
	x, err := exif.Decode(r)
	if err == nil || !exif.IsCriticalError(err) {
		return x, nil
	}
	return nil, err
}

// type exifDumper struct{}

// func (exifDumper) Walk(name exif.FieldName, tag *tiff.Tag) error {
// 	fmt.Printf("%s: %s\n", name, tag)
// 	return nil
// }

// getExifMetadata extract the date and location from the Exif data

func getExifMetadata(x *exif.Exif, local *time.Location) (*assets.Metadata, error) {
	var err error

	// _ = x.Walk(exifDumper{})

	md := &assets.Metadata{}
	// md.DateTaken, err = readGPSTimeStamp(x, local)
	// if err != nil || md.DateTaken.IsZero() {
	// GPS Time Stamp is not reliable

	md.DateTaken, err = readDateTime(x, exif.DateTimeOriginal, exif.SubSecTimeOriginal, local)
	if err != nil {
		md.DateTaken, err = readDateTime(x, exif.DateTime, exif.SubSecTime, local)
	}
	if err == nil {
		lat, lon, err := x.LatLong()
		if err == nil {
			md.Latitude = lat
			md.Longitude = lon
		}
	}
	return md, err
}

// readDateTime with subsecond when possible
func readDateTime(x *exif.Exif, dateTag exif.FieldName, subSecTag exif.FieldName, local *time.Location) (time.Time, error) {
	date, err := getTagSting(x, dateTag)
	if err != nil {
		return time.Time{}, err
	}
	subSec, err := getTagSting(x, subSecTag)
	if err == nil {
		subSec += "000"
		date = date + "." + subSec[:3]
	}
	return parseExifTime(date, local)
}

func parseExifTime(date string, local *time.Location) (time.Time, error) {
	date = strings.TrimSpace(date)
	var year, month, day, hour, minutes, sec, milli int
	date = strings.ReplaceAll(date, "-", ":")
	date = strings.ReplaceAll(date, "/", ":")
	_, err := fmt.Sscanf(date, "%d:%d:%d %d:%d:%d.%d", &year, &month, &day, &hour, &minutes, &sec, &milli)
	if (err != nil && err.Error() != "unexpected EOF") || year < 1900 || month == 0 || day == 0 {
		return time.Time{}, fmt.Errorf("invalid date format")
	}
	d := time.Date(year, time.Month(month), day, hour, minutes, sec, milli*int(time.Millisecond), local)
	return d, nil
}

func getTagSting(x *exif.Exif, tagName exif.FieldName) (string, error) {
	t, err := x.Get(tagName)
	if err != nil {
		return "", err
	}
	s := strings.TrimRight(strings.TrimLeft(t.String(), `"`), `"`)
	return s, nil
}
