package exif

import (
	"os"
	"testing"
	"time"
)

func TestReadCaptureInfo(t *testing.T) {
	tests := []struct {
		fileName   string
		wantTaken  time.Time
		wantOffset string // "" when the file has none
		wantLat    float64
		wantGPS    time.Time
	}{
		{
			fileName:   "DATA/PXL_20231006_063000139.jpg",
			wantTaken:  time.Date(2023, 10, 6, 6, 30, 0, int(139*time.Millisecond), time.UTC),
			wantOffset: "+02:00",
			wantLat:    48.8583736,
			wantGPS:    time.Date(2023, 10, 6, 6, 29, 56, 0, time.UTC),
		},
		{
			// this file has an offset tag, but it's blank ("   :  ")
			fileName:  "DATA/YG816507.jpg",
			wantTaken: time.Date(2024, 7, 8, 4, 35, 7, 0, time.UTC),
		},
	}
	for _, tt := range tests {
		t.Run(tt.fileName, func(t *testing.T) {
			f, err := os.Open(tt.fileName)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			got, err := ReadCaptureInfo(f, tt.fileName)
			if err != nil {
				t.Fatal(err)
			}
			if !got.DateTimeOriginal.Equal(tt.wantTaken) {
				t.Errorf("DateTimeOriginal = %v, want %v", got.DateTimeOriginal, tt.wantTaken)
			}
			offset := ""
			if got.Offset != nil {
				offset = got.Offset.String()
			}
			if offset != tt.wantOffset {
				t.Errorf("Offset = %q, want %q", offset, tt.wantOffset)
			}
			if !floatEquals(got.Latitude, tt.wantLat, 1e-6) {
				t.Errorf("Latitude = %v, want %v", got.Latitude, tt.wantLat)
			}
			if !got.GPSTime.Equal(tt.wantGPS) {
				t.Errorf("GPSTime = %v, want %v", got.GPSTime, tt.wantGPS)
			}
		})
	}
}

func TestParseExifOffset(t *testing.T) {
	tests := map[string]int{"+11:00": 11 * 3600, "-03:30": -(3*3600 + 1800), "+05:45": 5*3600 + 45*60}
	for s, want := range tests {
		loc := parseExifOffset(s)
		if loc == nil {
			t.Errorf("%q: got nil", s)
			continue
		}
		if _, got := time.Date(2020, 1, 1, 0, 0, 0, 0, loc).Zone(); got != want {
			t.Errorf("%q: offset %d, want %d", s, got, want)
		}
	}
	for _, s := range []string{"", "   :  ", "+1100", "+25:00", "Z"} {
		if parseExifOffset(s) != nil {
			t.Errorf("%q: want nil", s)
		}
	}
}
