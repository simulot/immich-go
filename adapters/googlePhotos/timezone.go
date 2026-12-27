package gp

import (
	"context"
	"io"
	"math"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ringsaturn/tzf"
	"github.com/simulot/immich-go/internal/assets"
	"github.com/simulot/immich-go/internal/exif"
	"github.com/simulot/immich-go/internal/gen"
)

// Google Takeout's JSON stores each photo's instant, but not its time zone.
// This file chooses which of many sources to pick its time zone from.

type zoneSource string

const (
	zoneFromOffsetTag   zoneSource = "file offset"
	zoneFromGPS         zoneSource = "GPS"
	zoneFromFileName    zoneSource = "file name"
	zoneFromCameraClock zoneSource = "camera clock"
	zoneFromNeighbour   zoneSource = "nearby photo"
	zoneFromDefault     zoneSource = "default"
)

const (
	// enough for the Exif block of a photo
	maxExifRead = 256 * 1024
	// a GPS fix taken this long before the photo is to be regarded as "stale" and disregarded for time zone purposes (but still kept to display on the map)
	maxGPSAge = 6 * time.Hour
	// if another photo taken this close has a more reliable zone, use that instead of the camera clock, which may still be set to the previous time zone
	cameraCheckWindow = time.Hour
	// a photo with no time zone information uses the zone of the nearest photo, if that was taken within this time
	neighbourWindow = 6 * time.Hour
)

// ownZone is what a photo says about its time zone from its own sources, before looking at nearby photos (which can replace a camera-clock zone or fill in a missing one).
// Its own sources are the file name, the file's Exif, and its Takeout JSON.
type ownZone struct {
	instant         time.Time
	loc             *time.Location // nil when none of the photo's own sources gives a zone; one is then borrowed from a nearby photo, or the default used
	source          zoneSource
	usesFileInstant bool // instant is the file's own time (it has an offset tag) instead of Google's, which can differ
	staleCopy       bool // Google's location is just the file's stale GPS fix: don't send it to Immich
}

// prepareCaptureZones reads each photo's ownZone and indexes them by time before any is resolved, as a photo's nearest neighbour may be in another folder.
func (toc *TakeoutCmd) prepareCaptureZones(ctx context.Context) error {
	toc.ownZones = map[*assets.Asset]ownZone{}
	toc.zoneIndex = zoneIndex{}
	exifCache := map[fileKeyTracker]exif.CaptureInfo{}
	dr := toc.InclusionFlags.DateRange
	toc.app.Log().Info("reading capture times to choose time zones")
	for _, dir := range gen.MapKeysSorted(toc.catalogs) {
		for _, a := range toc.catalogs[dir].matchedFiles {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			md := a.FromApplication
			if md == nil || md.DateTaken.IsZero() {
				continue
			}
			// only photos near the date range can matter
			if dr.IsSet() && (md.DateTaken.Before(dr.After.AddDate(0, 0, -2)) || md.DateTaken.After(dr.Before.AddDate(0, 0, 2))) {
				continue
			}
			key := fileKeyTracker{baseName: path.Base(a.File.Name()), size: int64(a.FileSize)}
			file, ok := exifCache[key]
			if !ok {
				file = readCaptureInfo(a)
				exifCache[key] = file
			}
			own := photoZone(md.DateTaken, file, md.Latitude, md.Longitude, a.OriginalFileName)
			toc.ownZones[a] = own
			toc.zoneIndex.add(own)
		}
	}
	toc.zoneIndex.build()
	return nil
}

// setCaptureZone puts the photo's date in the chosen time zone.
// The date isn't sent to Immich if the file already has the right one, and its position isn't sent if it was copied from a stale GPS fix.
func (toc *TakeoutCmd) setCaptureZone(a *assets.Asset) {
	md := a.FromApplication
	own, ok := toc.ownZones[a]
	if !ok {
		// this should not be reached, unless this function is called with a photo that has not been prepared by prepareCaptureZones
		if md == nil || md.DateTaken.IsZero() {
			return
		}
		own = photoZone(md.DateTaken, readCaptureInfo(a), md.Latitude, md.Longitude, a.OriginalFileName)
	}
	// a photo and its edit, or a live photo and its video, share one Metadata: change a copy
	ownMD := *md
	md = &ownMD
	a.FromApplication = md
	loc, source := toc.zoneIndex.resolve(own, toc.tz)
	md.DateTaken = own.instant.In(loc)
	// Immich reads the same date and offset from the file: leave it alone
	md.KeepFileDate = own.usesFileInstant && source == zoneFromOffsetTag
	if own.staleCopy {
		// Immich would take the zone from a position sent with the date; it still reads the position from the file
		md.Latitude, md.Longitude = 0, 0
	}
	a.CaptureDate = md.DateTaken
	toc.app.Log().Debug("capture time zone", "file", a.File, "date", md.DateTaken.Format(time.RFC3339), "source", source)
}

// photoZone applies the rules that need only the photo itself.
func photoZone(taken time.Time, file exif.CaptureInfo, lat, lon float64, name string) ownZone {
	own := ownZone{instant: taken}
	// a file with an offset has the right instant, even when Google's differs
	if file.Offset != nil && !file.DateTimeOriginal.IsZero() {
		own.instant = file.DateTimeOriginal
		own.usesFileInstant = true
	}
	own.loc, own.source = captureZone(own.instant, file, lat, lon, name)
	own.staleCopy = staleFix(file.GPSTime, own.instant) && samePosition(lat, lon, file.Latitude, file.Longitude)
	return own
}

// captureZone gets the time zone from the photo's own file and JSON, trying the most reliable source first. It returns nil if none of them gives one.
func captureZone(taken time.Time, file exif.CaptureInfo, lat, lon float64, name string) (*time.Location, zoneSource) {
	fileGPS := file.Latitude != 0 || file.Longitude != 0
	if file.Offset != nil {
		// near a border, a phone can get the wrong time zone from a cell tower on the other side, so a recent GPS fix is more reliable
		if fileGPS && !file.GPSTime.IsZero() && !staleFix(file.GPSTime, taken) {
			if loc := zoneAt(file.Latitude, file.Longitude); loc != nil && offsetAt(taken, loc) != offsetAt(taken, file.Offset) {
				return loc, zoneFromGPS
			}
		}
		return file.Offset, zoneFromOffsetTag
	}
	if fileGPS {
		lat, lon = file.Latitude, file.Longitude
		// Google's position is usually copied from the file, so it's stale too
		if staleFix(file.GPSTime, taken) {
			lat, lon = 0, 0
		}
	}
	if loc := zoneAt(lat, lon); loc != nil {
		return loc, zoneFromGPS
	}
	// after a flight, some phones used the new time zone in file names before updating the camera clock
	if loc := offsetFromLocal(nameTime(name), taken); loc != nil {
		return loc, zoneFromFileName
	}
	if loc := offsetFromLocal(file.DateTimeOriginal, taken); loc != nil {
		return loc, zoneFromCameraClock
	}
	return nil, zoneFromDefault
}

// zoneIndex is sorted by instant, to find a photo's neighbours.
type zoneIndex struct {
	strong       []zoneMark // from the offset tag, GPS or file name
	cameraClocks []ownZone  // from the camera clock, not corrected yet
	known        []zoneMark // all of the above, with the camera clocks corrected by build
}

type zoneMark struct {
	at  time.Time
	loc *time.Location
}

func (zi *zoneIndex) add(own ownZone) {
	if own.loc == nil {
		return
	}
	if own.source == zoneFromCameraClock {
		zi.cameraClocks = append(zi.cameraClocks, own)
		return
	}
	zi.strong = append(zi.strong, zoneMark{at: own.instant, loc: own.loc})
}

// build must be called after the last add and before resolve.
func (zi *zoneIndex) build() {
	sortByTime(zi.strong)
	zi.known = slices.Clone(zi.strong)
	for _, own := range zi.cameraClocks {
		// a photo with no time zone may use this one's, so store the zone this photo ends up with, not the one its camera clock was set to
		loc, _ := zi.resolve(own, own.loc)
		zi.known = append(zi.known, zoneMark{at: own.instant, loc: loc})
	}
	sortByTime(zi.known)
}

func sortByTime(marks []zoneMark) {
	sort.Slice(marks, func(i, j int) bool { return marks[i].at.Before(marks[j].at) })
}

// resolve decides which time zone to use for a photo: its own, a nearby photo's, or defaultZone (--time-zone, or the computer's time zone if that isn't set).
func (zi *zoneIndex) resolve(own ownZone, defaultZone *time.Location) (*time.Location, zoneSource) {
	switch own.source {
	case zoneFromCameraClock:
		// a camera clock may not have been changed to the new zone
		if loc := nearestZone(zi.strong, own.instant, cameraCheckWindow); loc != nil && offsetAt(own.instant, loc) != offsetAt(own.instant, own.loc) {
			return loc, zoneFromNeighbour
		}
	case zoneFromDefault:
		if loc := nearestZone(zi.known, own.instant, neighbourWindow); loc != nil {
			return loc, zoneFromNeighbour
		}
		return defaultZone, zoneFromDefault
	}
	return own.loc, own.source
}

// nearestZone returns nil when no mark is within the window.
func nearestZone(marks []zoneMark, t time.Time, window time.Duration) *time.Location {
	i := sort.Search(len(marks), func(i int) bool { return !marks[i].at.Before(t) })
	var best *zoneMark
	for _, j := range []int{i - 1, i} {
		if j < 0 || j >= len(marks) || absDuration(marks[j].at.Sub(t)) > window {
			continue
		}
		if best == nil || absDuration(marks[j].at.Sub(t)) < absDuration(best.at.Sub(t)) {
			best = &marks[j]
		}
	}
	if best == nil {
		return nil
	}
	return best.loc
}

// readCaptureInfo reads only the start of the file, and returns an empty CaptureInfo on any error.
func readCaptureInfo(a *assets.Asset) exif.CaptureInfo {
	f, err := a.File.Open()
	if err != nil {
		return exif.CaptureInfo{}
	}
	defer f.Close()
	ci, _ := exif.ReadCaptureInfo(io.LimitReader(f, maxExifRead), a.File.Name())
	return ci
}

// offsetFromLocal works out a photo's time zone from its local time (in the file name or camera clock) and the UTC time it was taken: 14:40 local and 09:10 UTC gives +5:30.
// local's zone isn't known yet, so it's passed in as if it were UTC.
func offsetFromLocal(local, taken time.Time) *time.Location {
	if local.IsZero() {
		return nil
	}
	diff := local.Sub(taken)
	// time zones are multiples of 15 minutes from -12 to +14 hours, so any other difference isn't a time zone (2 minutes off is allowed, as the two times often differ slightly)
	offset := diff.Round(15 * time.Minute)
	if absDuration(diff-offset) > 2*time.Minute || offset < -12*time.Hour || offset > 14*time.Hour {
		return nil
	}
	return time.FixedZone("", int(offset.Seconds()))
}

// staleFix is false when the time of the fix is unknown.
func staleFix(fix, taken time.Time) bool {
	return !fix.IsZero() && absDuration(taken.Sub(fix)) > maxGPSAge
}

// samePosition tells whether two positions are within about 10 m.
func samePosition(lat1, lon1, lat2, lon2 float64) bool {
	return math.Abs(lat1-lat2) < 1e-4 && math.Abs(lon1-lon2) < 1e-4
}

func offsetAt(t time.Time, loc *time.Location) int {
	_, offset := t.In(loc).Zone()
	return offset
}

// wallClockIn reads t's wall clock as a time in loc, to compare local dates across zones.
func wallClockIn(t time.Time, loc *time.Location) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), loc)
}

var tzFinder = sync.OnceValues(tzf.NewDefaultFinder)

// zoneAt returns nil for 0,0 (no position) and where no zone is found.
func zoneAt(lat, lon float64) *time.Location {
	if lat == 0 && lon == 0 {
		return nil
	}
	finder, err := tzFinder()
	if err != nil {
		return nil
	}
	name := finder.GetTimezoneName(lon, lat)
	if name == "" {
		return nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil
	}
	return loc
}

// File names holding the local time of the shot. Pixel's PXL_ names are in UTC, so they aren't here.
var localTimeNames = []*regexp.Regexp{
	regexp.MustCompile(`^Screenshot_(\d{4})-(\d\d)-(\d\d)-(\d\d)-(\d\d)-(\d\d)`),
	regexp.MustCompile(`^Screenshot_(\d{4})(\d\d)(\d\d)-(\d\d)(\d\d)(\d\d)`),
	regexp.MustCompile(`(?:^|_)(?:IMG|VID|PANO|MVIMG|ingress)_(\d{4})(\d\d)(\d\d)_(\d\d)(\d\d)(\d\d)`),
	regexp.MustCompile(`_BURST(\d{4})(\d\d)(\d\d)(\d\d)(\d\d)(\d\d)`),
	regexp.MustCompile(`^Burst_Cover_\w*?_(\d{4})(\d\d)(\d\d)(\d\d)(\d\d)(\d\d)`),
	regexp.MustCompile(`^(\d{4})(\d\d)(\d\d)_(\d\d)(\d\d)(\d\d)(?:\D|$)`), // Samsung
}

// nameTime returns the file name's wall clock as a UTC time, for offsetFromLocal; zero when there's none.
func nameTime(name string) time.Time {
	for _, re := range localTimeNames {
		if m := re.FindStringSubmatch(name); m != nil {
			if t, err := time.Parse("20060102150405", strings.Join(m[1:], "")); err == nil {
				return t
			}
		}
	}
	return time.Time{}
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
