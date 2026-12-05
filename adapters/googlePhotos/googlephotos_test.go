package gp

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"testing"
	"time"

	"github.com/simulot/immich-go/internal/filenames"
	"github.com/simulot/immich-go/internal/filetypes"
	"github.com/simulot/immich-go/internal/fshelper"
)

// mockFS implements a simple fs.FS for testing
type mockFS struct{}

func (m mockFS) Open(name string) (fs.File, error) {
	return nil, fs.ErrNotExist
}

func (m mockFS) Name() string {
	return "test.zip"
}

func Test_TakeoutCmd_passOneFsWalk(t *testing.T) {
	t.Parallel()

	t.Run("pass: fs.ErrNotExist should not error", func(t *testing.T) {
		t.Parallel()

		toc := &TakeoutCmd{}

		err := toc.passOneFsWalk(t.Context(), mockFS{})
		if err != nil {
			t.Fatalf("expected no error, got %v", err)
		}
	})
}

func TestMakeAssetAppliesMatchedSidecarMetadata(t *testing.T) {
	toc := &TakeoutCmd{infoCollector: filenames.NewInfoCollector(time.UTC, filetypes.DefaultSupportedMedia)}
	for _, tc := range []struct {
		name     string
		title    string
		wantName string
	}{
		{name: "empty title retains archive filename", wantName: "sample.png"},
		{name: "populated title restores filename", title: "original.png.json", wantName: "original.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sidecar GoogleMetaData
			data := fmt.Sprintf(`{"title":%q,"photoTakenTime":{"timestamp":"1609459200"},"description":"Takeout caption","favorited":true}`, tc.title)
			if err := json.Unmarshal([]byte(data), &sidecar); err != nil {
				t.Fatal(err)
			}
			md := sidecar.AsMetadata(fshelper.FSName(nil, "sample.png.json"), false)
			a := toc.makeAsset(t.Context(), "", &assetFile{base: "sample.png"}, md)
			if a.OriginalFileName != tc.wantName {
				t.Errorf("original filename = %q, want %q", a.OriginalFileName, tc.wantName)
			}
			if !a.CaptureDate.Equal(time.Unix(1609459200, 0)) {
				t.Errorf("capture date = %v, want the sidecar timestamp", a.CaptureDate)
			}
			if a.Description != "Takeout caption" || !a.Favorite {
				t.Errorf("description = %q, favorite = %t, want the sidecar caption and favorite", a.Description, a.Favorite)
			}
			if a.FromApplication != md {
				t.Error("asset did not retain the matched sidecar")
			}
		})
	}
}
