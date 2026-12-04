package gp

import (
	"io"
	"io/fs"
	"log/slog"
	"testing"
	"time"

	"github.com/simulot/immich-go/internal/assets"
	"github.com/simulot/immich-go/internal/assettracker"
	"github.com/simulot/immich-go/internal/fileevent"
	"github.com/simulot/immich-go/internal/filenames"
	"github.com/simulot/immich-go/internal/fileprocessor"
	"github.com/simulot/immich-go/internal/filetypes"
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

func TestSolvePuzzleDoesNotRenameUnrelatedPhoto(t *testing.T) {
	const original = "6.JPG"
	const edited = "6-modifié.JPG"
	const unrelated = "6229D933-A9ED-42C5-9436-141C3CC97D03.jpg"
	date := time.Date(2023, time.March, 6, 12, 0, 0, 0, time.UTC)
	toc := &TakeoutCmd{
		KeepJSONLess:   true,
		supportedMedia: filetypes.DefaultSupportedMedia,
		infoCollector:  filenames.NewInfoCollector(time.UTC, filetypes.DefaultSupportedMedia),
		processor:      fileprocessor.New(assettracker.New(), fileevent.NewRecorder(slog.New(slog.NewTextHandler(io.Discard, nil)))),
		catalogs: map[string]directoryCatalog{
			"Photos": {
				jsons: map[string]*assets.Metadata{
					"6.JPG.supplemental-metadata.json": {FileName: original, DateTaken: date},
				},
				unMatchedFiles: map[string]*assetFile{
					original:  {base: original},
					edited:    {base: edited},
					unrelated: {base: unrelated},
				},
				matchedFiles: make(map[string]*assets.Asset),
			},
		},
	}
	if err := toc.solvePuzzle(t.Context()); err != nil {
		t.Fatal(err)
	}
	found := toc.catalogs["Photos"].matchedFiles
	if asset := found[edited]; asset == nil || asset.Kind != assets.KindEdited || !asset.CaptureDate.Equal(date) {
		t.Errorf("edited photo did not get its original's metadata: %+v", asset)
	}
	if asset := found[unrelated]; asset == nil || asset.OriginalFileName != unrelated || asset.FromApplication != nil || asset.Kind == assets.KindEdited {
		t.Errorf("unrelated photo borrowed the short filename's metadata: %+v", asset)
	}
}
