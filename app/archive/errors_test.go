package archive

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/simulot/immich-go/app"
	"github.com/simulot/immich-go/internal/assets"
	"github.com/simulot/immich-go/internal/fileevent"
	"github.com/simulot/immich-go/internal/fshelper"
	"github.com/spf13/cobra"
)

type archiveTestReader struct {
	assets []*assets.Asset
	ctx    context.Context
	err    error
}

func (r *archiveTestReader) Browse(ctx context.Context) chan *assets.Group {
	r.ctx = ctx
	out := make(chan *assets.Group, 1)
	if len(r.assets) != 0 {
		out <- assets.NewGroup(assets.GroupByNone, r.assets...)
	}
	close(out)
	return out
}

func (r *archiveTestReader) BrowseError() error {
	return r.err
}

func TestArchiveWriteErrorsFollowPolicy(t *testing.T) {
	source := fstest.MapFS{"valid.jpg": {Data: []byte("valid")}}
	for _, tc := range []struct {
		name      string
		policy    string
		broken    []string
		wantError int64
		wantValid bool
	}{
		{name: "stop", policy: "stop", broken: []string{"missing-1.jpg", "missing-2.jpg"}, wantError: 1},
		{name: "continue", policy: "continue", broken: []string{"missing-1.jpg", "missing-2.jpg"}, wantError: 2, wantValid: true},
		{name: "limit reached", policy: "1", broken: []string{"missing-1.jpg", "missing-2.jpg"}, wantError: 2},
		{name: "below limit", policy: "2", broken: []string{"missing-1.jpg"}, wantError: 1, wantValid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append(append([]string(nil), tc.broken...), "valid.jpg")
			reader := &archiveTestReader{assets: make([]*assets.Asset, 0, len(args))}
			for _, name := range args {
				reader.assets = append(reader.assets, &assets.Asset{
					File:     fshelper.FSName(source, name),
					NameInfo: assets.NameInfo{Base: name},
				})
			}

			cmd := &cobra.Command{}
			cmd.SetContext(t.Context())
			application := app.New(t.Context(), cmd)
			application.SetLog(&app.Log{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
			if err := application.OnErrors.Set(tc.policy); err != nil {
				t.Fatal(err)
			}
			dest := t.TempDir()
			archive := &ArchiveCmd{app: application, ArchivePath: dest}
			if err := archive.Run(cmd, reader); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("archive error = %v, want the missing-file error", err)
			}

			if reader.ctx == nil || !errors.Is(reader.ctx.Err(), context.Canceled) {
				t.Error("archive did not cancel its reader context on return")
			}
			counts := application.FileProcessor().GetEventCounts()
			if got := counts[fileevent.ErrorFileAccess]; got != tc.wantError {
				t.Errorf("write errors = %d, want %d", got, tc.wantError)
			}
			content, err := os.ReadFile(filepath.Join(dest, "no-date", "valid.jpg"))
			if tc.wantValid {
				if err != nil || string(content) != "valid" {
					t.Errorf("valid asset was not written: %q, %v", content, err)
				}
			} else if !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("archive did not stop before the valid asset: %v", err)
			}
		})
	}
}

func TestArchiveReturnsReaderFailure(t *testing.T) {
	cause := errors.New("source archive could not be read")
	reader := &archiveTestReader{err: cause}
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	application := app.New(t.Context(), cmd)
	application.SetLog(&app.Log{Logger: slog.New(slog.DiscardHandler)})
	archive := &ArchiveCmd{app: application, ArchivePath: t.TempDir()}
	if err := archive.Run(cmd, reader); !errors.Is(err, cause) {
		t.Errorf("archive error = %v, want %v", err, cause)
	}
}
