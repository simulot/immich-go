package folder

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/simulot/immich-go/app"
	"github.com/simulot/immich-go/internal/gen"
	"github.com/simulot/immich-go/internal/worker"
)

const iCloudTestVideoName = "IMG_26892.MOV"

func iCloudTestExport(t *testing.T, video string, dates ...string) fs.FS {
	t.Helper()

	var data bytes.Buffer
	z := zip.NewWriter(&data)
	add := func(name, contents string) {
		t.Helper()
		w, err := z.Create("Photos/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, contents); err != nil {
			t.Fatal(err)
		}
	}
	if video != "" {
		add(iCloudTestVideoName, video)
	}
	if len(dates) != 0 {
		var csv strings.Builder
		csv.WriteString("imgName,fileChecksum,favorite,hidden,deleted,originalCreationDate,viewCount,importDate\n")
		for _, date := range dates {
			csv.WriteString(iCloudTestVideoName + ",,no,no,no,\"" + date + "\",0,\n")
		}
		add("Photo Details.csv", csv.String())
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := zip.NewReader(bytes.NewReader(data.Bytes()), int64(data.Len()))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestICloudCaptureDates(t *testing.T) {
	const olderDate = "Saturday December 12,2020 8:11 AM GMT"
	const newerDate = "Saturday May 17,2025 12:40 PM GMT"
	older := time.Date(2020, time.December, 12, 8, 11, 0, 0, time.UTC)
	newer := time.Date(2025, time.May, 17, 12, 40, 0, 0, time.UTC)

	first := iCloudTestExport(t, "older video", olderDate)
	second := iCloudTestExport(t, "newer video", newerDate)
	video, err := os.ReadFile("DATA/not-motion/IMG_1234.mp4")
	if err != nil {
		t.Fatal(err)
	}
	embedded := time.Date(2023, time.October, 6, 6, 39, 9, 0, time.UTC)

	for _, tc := range []struct {
		name    string
		sources []fs.FS
		want    map[string]time.Time
	}{
		{
			name:    "duplicate names with their own dates",
			sources: []fs.FS{first, second},
			want:    map[string]time.Time{"older video": older, "newer video": newer},
		},
		{
			name:    "duplicate names in reverse input order",
			sources: []fs.FS{second, first},
			want:    map[string]time.Time{"older video": older, "newer video": newer},
		},
		{
			name:    "unique video with metadata in another input",
			sources: []fs.FS{iCloudTestExport(t, "older video"), iCloudTestExport(t, "", olderDate)},
			want:    map[string]time.Time{"older video": older},
		},
		{
			name:    "duplicate missing its own metadata",
			sources: []fs.FS{first, iCloudTestExport(t, "newer video")},
			want:    map[string]time.Time{"older video": older, "newer video": {}},
		},
		{
			name:    "conflicting records in one input",
			sources: []fs.FS{iCloudTestExport(t, "older video", olderDate, newerDate)},
			want:    map[string]time.Time{"older video": {}},
		},
		{
			name: "ambiguous CSV date falls back to the embedded date",
			sources: []fs.FS{
				iCloudTestExport(t, string(video)),
				iCloudTestExport(t, "", olderDate),
				iCloudTestExport(t, "", newerDate),
			},
			want: map[string]time.Time{string(video): embedded},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newTestFolderCmd(false)
			cmd.app.SetLog(&app.Log{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
			cmd.Recursive = true
			cmd.ICloudTakeout = true
			cmd.icloudMetaPass = true
			cmd.requiresDateInformation = true
			cmd.icloudMetas = gen.NewSyncMap[string, iCloudMeta]()
			cmd.fsyss = tc.sources
			cmd.pool = worker.NewPool(2)

			got := make(map[string]time.Time)
			for group := range cmd.Browse(t.Context()) {
				for _, asset := range group.Assets {
					data, err := fs.ReadFile(asset.File.FS(), asset.File.Name())
					if err != nil {
						t.Error(err)
						continue
					}
					got[string(data)] = asset.CaptureDate
					asset.Close()
				}
			}
			if len(got) != len(tc.want) {
				t.Errorf("got capture dates for %d files, want %d", len(got), len(tc.want))
			}
			for name, want := range tc.want {
				if date, ok := got[name]; !ok || !date.Equal(want) {
					t.Errorf("video %x: capture date = %v, want %v", sha256.Sum256([]byte(name)), date, want)
				}
			}
		})
	}
}
