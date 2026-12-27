package gp

import (
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/simulot/immich-go/app"
	"github.com/simulot/immich-go/internal/assets"
	"github.com/simulot/immich-go/internal/exif"
	"github.com/simulot/immich-go/internal/fshelper"
)

func plus(h, m int) *time.Location { return time.FixedZone("", (h*60+m)*60) }

func utcTime(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse(time.DateTime, s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// positions used below
const (
	elvasLat, elvasLon     = 38.8810, -7.1630  // +0 in winter, but a few km from Spain (+1)
	jakartaLat, jakartaLon = -6.2088, 106.8456 // +7
	delhiLat, delhiLon     = 28.6139, 77.2090  // +5:30
	mumbaiLat, mumbaiLon   = 19.0760, 72.8777  // +5:30
	guamLat, guamLon       = 13.4443, 144.7937 // +10
	parisLat, parisLon     = 48.8566, 2.3522   // +1, +2 in summer
)

func TestCaptureZone(t *testing.T) {
	utc := func(s string) time.Time { return utcTime(t, s) }
	tests := []struct {
		name       string
		taken      string // Google's photoTakenTime, UTC
		file       exif.CaptureInfo
		lat, lon   float64 // Google's geoData
		wantSource zoneSource
		wantLocal  string // empty when no zone is found
		wantOffset int    // in hours, only checked when it isn't 0
		wantStale  bool   // Google's position is a copy of the file's stale GPS fix
	}{
		{
			name:       "DSC_0042.JPG",
			taken:      "2024-03-09 22:46:40",
			file:       exif.CaptureInfo{DateTimeOriginal: time.Date(2024, 3, 10, 9, 46, 40, 0, plus(11, 0)), Offset: plus(11, 0)},
			wantSource: zoneFromOffsetTag, wantLocal: "2024-03-10 09:46:40", wantOffset: 11,
		},
		{
			// the phone got +1 from a cell tower across the border, but its GPS fix is recent and in +0, so the GPS zone is used
			name:       "PXL_20230114_100000000.jpg",
			taken:      "2023-01-14 10:00:00",
			file:       exif.CaptureInfo{DateTimeOriginal: time.Date(2023, 1, 14, 11, 0, 0, 0, plus(1, 0)), Offset: plus(1, 0), Latitude: elvasLat, Longitude: elvasLon, GPSTime: utc("2023-01-14 09:59:30")},
			wantSource: zoneFromGPS, wantLocal: "2023-01-14 10:00:00",
		},
		{
			// the same, but the GPS fix is 11 hours old, so the offset tag is used
			name:       "PXL_stale_fix.jpg",
			taken:      "2023-01-14 10:00:00",
			file:       exif.CaptureInfo{DateTimeOriginal: time.Date(2023, 1, 14, 11, 0, 0, 0, plus(1, 0)), Offset: plus(1, 0), Latitude: elvasLat, Longitude: elvasLon, GPSTime: utc("2023-01-13 23:00:00")},
			wantSource: zoneFromOffsetTag, wantLocal: "2023-01-14 11:00:00", wantOffset: 1,
		},
		{
			// after a flight, the camera clock is still on +10, but the GPS fix is in +7
			name:       "IMG_20190312_165700.jpg",
			taken:      "2019-03-12 09:57:00",
			file:       exif.CaptureInfo{DateTimeOriginal: utc("2019-03-12 19:57:00"), Latitude: jakartaLat, Longitude: jakartaLon, GPSTime: utc("2019-03-12 09:56:56")},
			wantSource: zoneFromGPS, wantLocal: "2019-03-12 16:57:00", wantOffset: 7,
		},
		{
			// after a flight, the file name and camera clock are both still on +7, but the GPS fix is in +5:30
			name:       "IMG_20190320_212752.jpg",
			taken:      "2019-03-20 14:27:52",
			file:       exif.CaptureInfo{DateTimeOriginal: utc("2019-03-20 21:27:52"), Latitude: delhiLat, Longitude: delhiLon, GPSTime: utc("2019-03-20 14:27:50")},
			wantSource: zoneFromGPS, wantLocal: "2019-03-20 19:57:52",
		},
		{
			// the GPS fix (+10) is from before a flight, so the zone comes from the file name (+7)
			name:  "IMG_20190305_214052.jpg",
			taken: "2019-03-05 14:40:52",
			file:  exif.CaptureInfo{DateTimeOriginal: utc("2019-03-05 21:40:52"), Latitude: guamLat, Longitude: guamLon, GPSTime: utc("2019-03-04 03:52:14")},
			lat:   guamLat, lon: guamLon,
			wantSource: zoneFromFileName, wantLocal: "2019-03-05 21:40:52", wantOffset: 7, wantStale: true,
		},
		{
			// the same photo, but its position was corrected in Google Photos, so Google's position isn't a copy of the stale fix
			name:  "IMG_20190305_214052.jpg",
			taken: "2019-03-05 14:40:52",
			file:  exif.CaptureInfo{DateTimeOriginal: utc("2019-03-05 21:40:52"), Latitude: guamLat, Longitude: guamLon, GPSTime: utc("2019-03-04 03:52:14")},
			lat:   jakartaLat, lon: jakartaLon,
			wantSource: zoneFromFileName, wantLocal: "2019-03-05 21:40:52", wantOffset: 7,
		},
		{
			// no GPS, and the file name is in the new zone (+5:30) but the camera clock is still on +7
			name:       "IMG_20190321_144008.jpg",
			taken:      "2019-03-21 09:10:08",
			file:       exif.CaptureInfo{DateTimeOriginal: utc("2019-03-21 16:10:08")},
			wantSource: zoneFromFileName, wantLocal: "2019-03-21 14:40:08",
		},
		{
			name:  "VID_20190322_090000.mp4",
			taken: "2019-03-22 03:30:00",
			lat:   mumbaiLat, lon: mumbaiLon, // only Google has the position
			wantSource: zoneFromGPS, wantLocal: "2019-03-22 09:00:00",
		},
		{
			name:       "paris_summer.jpg",
			taken:      "2024-07-12 10:00:00",
			file:       exif.CaptureInfo{Latitude: parisLat, Longitude: parisLon},
			wantSource: zoneFromGPS, wantLocal: "2024-07-12 12:00:00", wantOffset: 2,
		},
		{
			name:       "paris_winter.jpg",
			taken:      "2024-01-12 10:00:00",
			file:       exif.CaptureInfo{Latitude: parisLat, Longitude: parisLon},
			wantSource: zoneFromGPS, wantLocal: "2024-01-12 11:00:00", wantOffset: 1,
		},
		{
			name:       "00012XTR_00012_BURST20190318101530.jpg",
			taken:      "2019-03-18 03:15:33",
			file:       exif.CaptureInfo{DateTimeOriginal: utc("2019-03-18 10:15:33")},
			wantSource: zoneFromFileName, wantLocal: "2019-03-18 10:15:33", wantOffset: 7,
		},
		{
			// the camera clock was reset to 2002, but the file name has the right local time
			name:       "IMG_20180405_111335.jpg",
			taken:      "2018-04-05 01:13:35",
			file:       exif.CaptureInfo{DateTimeOriginal: utc("2002-12-08 12:00:00")},
			wantSource: zoneFromFileName, wantLocal: "2018-04-05 11:13:35", wantOffset: 10,
		},
		{
			name:       "Screenshot_2018-06-02-13-44-13.png",
			taken:      "2018-06-02 06:44:13",
			wantSource: zoneFromFileName, wantLocal: "2018-06-02 13:44:13", wantOffset: 7,
		},
		{
			name:       "Screenshot_20200511-131756.png",
			taken:      "2020-05-11 03:17:56",
			wantSource: zoneFromFileName, wantLocal: "2020-05-11 13:17:56", wantOffset: 10,
		},
		{
			// a burst's file name has the time of its first photo, which is 25 seconds before this one
			name:       "00031IMG_00031_BURST20190318101602_COVER.jpg",
			taken:      "2019-03-18 03:16:27",
			wantSource: zoneFromFileName, wantLocal: "2019-03-18 10:16:27", wantOffset: 7,
		},
		{
			// made by Google Photos from a burst
			name:       "Burst_Cover_GIF_Action_20190318101530.gif",
			taken:      "2019-03-18 03:15:34",
			wantSource: zoneFromFileName, wantLocal: "2019-03-18 10:15:34", wantOffset: 7,
		},
		{
			// Samsung camera
			name:       "20230715_143022.jpg",
			taken:      "2023-07-15 12:30:22",
			wantSource: zoneFromFileName, wantLocal: "2023-07-15 14:30:22", wantOffset: 2,
		},
		{
			name:       "20230715_143022_001.jpg",
			taken:      "2023-07-15 12:30:22",
			wantSource: zoneFromFileName, wantLocal: "2023-07-15 14:30:22", wantOffset: 2,
		},
		{
			// a photo from Facebook, whose name only looks like it starts with a date and time
			name:       "20230715_14302299123456789_123456789_n.jpg",
			taken:      "2023-07-15 12:30:22",
			wantSource: zoneFromDefault,
		},
		{
			name:       "original_3f1c2a9e-7b4d-4e8a-9c61-2d5e8f0a1b37_IMG_20210614_104650.jpg",
			taken:      "2021-06-14 00:46:50",
			wantSource: zoneFromFileName, wantLocal: "2021-06-14 10:46:50", wantOffset: 10,
		},
		{
			name:       "20190318-DSC_0101.jpg",
			taken:      "2019-03-18 05:41:00",
			file:       exif.CaptureInfo{DateTimeOriginal: utc("2019-03-18 12:41:00")},
			wantSource: zoneFromCameraClock, wantLocal: "2019-03-18 12:41:00", wantOffset: 7,
		},
		{
			// Pixel's PXL_ names are in UTC, so they don't give a time zone
			name:       "PXL_20250412_032849571.mp4",
			taken:      "2025-04-12 03:28:49",
			wantSource: zoneFromDefault,
		},
		{
			// a collage, whose camera time and file name are both over 23 hours from Google's time, which isn't a possible time zone
			name:       "IMG_20190319_131407-COLLAGE.jpg",
			taken:      "2019-03-18 14:00:01",
			file:       exif.CaptureInfo{DateTimeOriginal: utc("2019-03-19 13:14:07")},
			wantSource: zoneFromDefault,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			taken := utc(tt.taken)
			own := photoZone(taken, tt.file, tt.lat, tt.lon, tt.name)
			if own.source != tt.wantSource {
				t.Errorf("source = %s, want %s", own.source, tt.wantSource)
			}
			if own.staleCopy != tt.wantStale {
				t.Errorf("staleCopy = %t, want %t", own.staleCopy, tt.wantStale)
			}
			if own.loc == nil {
				if tt.wantLocal != "" {
					t.Errorf("no zone, want local time %s", tt.wantLocal)
				}
				return
			}
			got := own.instant.In(own.loc)
			if local := got.Format(time.DateTime); local != tt.wantLocal {
				t.Errorf("local time = %s, want %s", local, tt.wantLocal)
			}
			if _, offset := got.Zone(); tt.wantOffset != 0 && offset != tt.wantOffset*3600 {
				t.Errorf("offset = %s, want %+d h", got.Format("-07:00"), tt.wantOffset)
			}
		})
	}
}

func TestZoneIndexResolve(t *testing.T) {
	utc := func(s string) time.Time { return utcTime(t, s) }
	defaultZone := plus(10, 0)
	var zi zoneIndex
	// two phone photos in +5:30, and a later photo whose zone comes from its camera clock
	zi.add(ownZone{instant: utc("2019-03-25 05:39:00"), loc: plus(5, 30), source: zoneFromFileName})
	zi.add(ownZone{instant: utc("2019-03-25 06:38:00"), loc: plus(5, 30), source: zoneFromGPS})
	zi.add(ownZone{instant: utc("2021-08-07 02:00:00"), loc: defaultZone, source: zoneFromCameraClock})
	zi.build()

	tests := []struct {
		name       string
		own        ownZone
		wantSource zoneSource
		wantLocal  string
	}{
		{
			// a DSLR's clock is still on +7, but a phone photo taken 2 minutes earlier is in +5:30
			name:       "DSC_0201.jpg",
			own:        ownZone{instant: utc("2019-03-25 05:41:00"), loc: plus(7, 0), source: zoneFromCameraClock},
			wantSource: zoneFromNeighbour, wantLocal: "2019-03-25 11:11:00",
		},
		{
			name:       "DSC_0205-COLLAGE.jpg",
			own:        ownZone{instant: utc("2019-03-25 06:32:00"), loc: plus(7, 0), source: zoneFromCameraClock},
			wantSource: zoneFromNeighbour, wantLocal: "2019-03-25 12:02:00",
		},
		{
			name:       "camera clock agreeing with its neighbours",
			own:        ownZone{instant: utc("2019-03-25 06:00:00"), loc: plus(5, 30), source: zoneFromCameraClock},
			wantSource: zoneFromCameraClock, wantLocal: "2019-03-25 11:30:00",
		},
		{
			name:       "camera clock with nothing within an hour",
			own:        ownZone{instant: utc("2019-03-25 09:00:00"), loc: plus(7, 0), source: zoneFromCameraClock},
			wantSource: zoneFromCameraClock, wantLocal: "2019-03-25 16:00:00",
		},
		{
			// a video with no time zone, taken 4 hours after the last photo
			name:       "PXL_20190325_103800000.mp4",
			own:        ownZone{instant: utc("2019-03-25 10:38:00"), source: zoneFromDefault},
			wantSource: zoneFromNeighbour, wantLocal: "2019-03-25 16:08:00",
		},
		{
			// a video with no time zone uses the nearest photo's, even if that photo's zone comes from its camera clock
			name:       "PXL_20210807_030000000.mp4",
			own:        ownZone{instant: utc("2021-08-07 03:00:00"), source: zoneFromDefault},
			wantSource: zoneFromNeighbour, wantLocal: "2021-08-07 13:00:00",
		},
		{
			name:       "nothing within 6 hours",
			own:        ownZone{instant: utc("2020-06-01 00:00:00"), source: zoneFromDefault},
			wantSource: zoneFromDefault, wantLocal: "2020-06-01 10:00:00",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			loc, source := zi.resolve(tt.own, defaultZone)
			if source != tt.wantSource {
				t.Errorf("source = %s, want %s", source, tt.wantSource)
			}
			if local := tt.own.instant.In(loc).Format(time.DateTime); local != tt.wantLocal {
				t.Errorf("local time = %s, want %s", local, tt.wantLocal)
			}
		})
	}
}

// A photo with no time zone must get the zone the nearest photo ends up with, not the one its camera clock was set to.
func TestZoneIndexCorrectedCameraClock(t *testing.T) {
	start := utcTime(t, "2019-03-25 06:00:00")
	at := func(minutes int) time.Time { return start.Add(time.Duration(minutes) * time.Minute) }
	phone := func(minutes int) ownZone {
		return ownZone{instant: at(minutes), loc: plus(5, 30), source: zoneFromGPS}
	}
	camera := func(minutes int, loc *time.Location) ownZone {
		return ownZone{instant: at(minutes), loc: loc, source: zoneFromCameraClock}
	}
	oldZone := plus(7, 0)

	tests := []struct {
		name  string
		zones []ownZone
		video int // minutes after start
		want  string
	}{
		{"phone, camera, video", []ownZone{phone(0), camera(41, oldZone)}, 46, "+05:30"},
		{"video, camera, phone", []ownZone{camera(5, oldZone), phone(46)}, 0, "+05:30"},
		{"camera, video, phone", []ownZone{camera(0, oldZone), phone(50)}, 5, "+05:30"},
		{"camera added before the phone", []ownZone{camera(41, oldZone), phone(0)}, 46, "+05:30"},
		{"several camera photos", []ownZone{phone(0), camera(20, oldZone), camera(40, oldZone), camera(55, oldZone)}, 60, "+05:30"},
		{"video hours after the camera", []ownZone{phone(0), camera(50, oldZone)}, 400, "+05:30"},
		{"camera behind instead of ahead", []ownZone{phone(0), camera(41, plus(1, 0))}, 46, "+05:30"},
		{"camera already on the right zone", []ownZone{phone(0), camera(41, plus(5, 30))}, 46, "+05:30"},
		// no phone photo within an hour of the camera's, so its clock is trusted
		{"camera clock not corrected", []ownZone{phone(0), camera(90, oldZone)}, 95, "+07:00"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var zi zoneIndex
			for _, own := range tt.zones {
				zi.add(own)
			}
			zi.build()
			loc, source := zi.resolve(ownZone{instant: at(tt.video), source: zoneFromDefault}, plus(10, 0))
			if source != zoneFromNeighbour {
				t.Errorf("source = %s, want %s", source, zoneFromNeighbour)
			}
			if got := at(tt.video).In(loc).Format("-07:00"); got != tt.want {
				t.Errorf("offset = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestSetCaptureZone(t *testing.T) {
	// the test photo was taken at 2023-10-06 08:30:00.139 +02:00
	fsys := os.DirFS("../../internal/exif/DATA")
	a := app.New(t.Context(), nil)
	a.Log().Logger = slog.New(slog.DiscardHandler)
	toc := &TakeoutCmd{app: a, tz: time.UTC, ownZones: map[*assets.Asset]ownZone{}}
	fileTime := time.Date(2023, 10, 6, 6, 30, 0, 139e6, time.UTC)

	tests := []struct {
		name  string
		taken time.Time
	}{
		{"same instant as the file", time.Date(2023, 10, 6, 6, 30, 0, 0, time.UTC)},
		// for some photos, Google uses the time of an old GPS fix instead of the time the photo was taken
		{"Google's time is 30 minutes early", time.Date(2023, 10, 6, 6, 0, 0, 0, time.UTC)},
	}
	for _, tt := range tests {
		// if the photo wasn't prepared by prepareCaptureZones, setCaptureZone reads the file itself
		for _, prepared := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, prepared %t", tt.name, prepared), func(t *testing.T) {
				md := &assets.Metadata{DateTaken: tt.taken}
				asset := &assets.Asset{
					File:             fshelper.FSName(fsys, "PXL_20231006_063000139.jpg"),
					OriginalFileName: "PXL_20231006_063000139.jpg",
					FromApplication:  md,
				}
				if prepared {
					toc.ownZones[asset] = photoZone(md.DateTaken, readCaptureInfo(asset), 0, 0, asset.OriginalFileName)
				}
				toc.setCaptureZone(asset)
				if !asset.FromApplication.KeepFileDate {
					t.Error("KeepFileDate = false, want true")
				}
				if !asset.CaptureDate.Equal(fileTime) {
					t.Errorf("CaptureDate = %s, want the file's %s", asset.CaptureDate, fileTime)
				}
				if got := asset.CaptureDate.Format("-07:00"); got != "+02:00" {
					t.Errorf("offset = %s, want +02:00", got)
				}
			})
		}
	}

	t.Run("unprepared, without Google's metadata", func(t *testing.T) {
		asset := &assets.Asset{File: fshelper.FSName(fsys, "PXL_20231006_063000139.jpg"), CaptureDate: fileTime}
		toc.setCaptureZone(asset)
		if !asset.CaptureDate.Equal(fileTime) {
			t.Errorf("CaptureDate = %s, want it unchanged", asset.CaptureDate)
		}
	})
}

func TestSetCaptureZoneDropsStalePosition(t *testing.T) {
	a := app.New(t.Context(), nil)
	a.Log().Logger = slog.New(slog.DiscardHandler)
	toc := &TakeoutCmd{app: a, tz: time.UTC, ownZones: map[*assets.Asset]ownZone{}}
	taken := utcTime(t, "2019-03-05 14:40:52")
	for _, stale := range []bool{true, false} {
		md := &assets.Metadata{DateTaken: taken, Latitude: guamLat, Longitude: guamLon}
		asset := &assets.Asset{File: fshelper.FSName(os.DirFS("."), "IMG_20190305_214052.jpg"), FromApplication: md}
		toc.ownZones[asset] = ownZone{instant: taken, loc: plus(7, 0), source: zoneFromFileName, staleCopy: stale}
		toc.setCaptureZone(asset)
		if sent := asset.FromApplication.Latitude != 0 || asset.FromApplication.Longitude != 0; sent == stale {
			t.Errorf("stale copy %t: position sent = %t", stale, sent)
		}
		if got := asset.CaptureDate.Format("15:04 -07:00"); got != "21:40 +07:00" {
			t.Errorf("stale copy %t: capture date = %s, want 21:40 +07:00", stale, got)
		}
	}
}

// A photo and its edit, or a live photo and its video, share one JSON, but each file needs its own date and position.
func TestSetCaptureZoneSharedJSON(t *testing.T) {
	a := app.New(t.Context(), nil)
	a.Log().Logger = slog.New(slog.DiscardHandler)
	toc := &TakeoutCmd{app: a, tz: time.UTC, ownZones: map[*assets.Asset]ownZone{}}
	taken := utcTime(t, "2019-03-05 14:40:52")
	md := &assets.Metadata{DateTaken: taken, Latitude: guamLat, Longitude: guamLon}

	tagged := &assets.Asset{File: fshelper.FSName(os.DirFS("."), "IMG_0001.HEIC"), FromApplication: md}
	toc.ownZones[tagged] = ownZone{instant: taken.Add(time.Second), loc: plus(7, 0), source: zoneFromOffsetTag, usesFileInstant: true, staleCopy: true}
	untagged := &assets.Asset{File: fshelper.FSName(os.DirFS("."), "IMG_0001.MP4"), FromApplication: md}
	toc.ownZones[untagged] = ownZone{instant: taken, loc: plus(10, 0), source: zoneFromGPS}

	toc.setCaptureZone(tagged)
	toc.setCaptureZone(untagged)

	for _, tt := range []struct {
		asset        *assets.Asset
		wantDate     string
		wantKeep     bool
		wantPosition bool
	}{
		{tagged, "2019-03-05T21:40:53+07:00", true, false},
		{untagged, "2019-03-06T00:40:52+10:00", false, true},
	} {
		tt.asset.UseMetadata(tt.asset.FromApplication) // the upload does this too
		name := tt.asset.File.Name()
		if got := tt.asset.CaptureDate.Format(time.RFC3339); got != tt.wantDate {
			t.Errorf("%s: capture date = %s, want %s", name, got, tt.wantDate)
		}
		if got := tt.asset.FromApplication.KeepFileDate; got != tt.wantKeep {
			t.Errorf("%s: KeepFileDate = %t, want %t", name, got, tt.wantKeep)
		}
		if got := tt.asset.Latitude != 0 || tt.asset.Longitude != 0; got != tt.wantPosition {
			t.Errorf("%s: position sent = %t, want %t", name, got, tt.wantPosition)
		}
	}
}
