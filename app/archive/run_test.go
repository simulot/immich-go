package archive

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/simulot/immich-go/app"
	"github.com/simulot/immich-go/internal/assets"
	"github.com/simulot/immich-go/internal/exif/sidecars/jsonsidecar"
	"github.com/simulot/immich-go/internal/fileevent"
	"github.com/spf13/cobra"
)

func TestArchiveDryRun(t *testing.T) {
	input := t.TempDir()
	var photo, metadata bytes.Buffer
	if err := jpeg.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 1, 1)), nil); err != nil {
		t.Fatal(err)
	}
	if err := jsonsidecar.Write(&assets.Metadata{
		FileName:  "photo.jpg",
		DateTaken: time.Date(2024, time.June, 15, 12, 0, 0, 0, time.UTC),
	}, &metadata); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(input, "photo.jpg"), photo.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(input, "photo.jpg.JSON"), metadata.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name     string
		dryRun   bool
		existing bool
	}{
		{name: "dry run with new destination", dryRun: true},
		{name: "dry run with existing destination", dryRun: true, existing: true},
		{name: "regular archive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "archive")
			sentinel := filepath.Join(dest, "existing.txt")
			if tc.existing {
				if err := os.Mkdir(dest, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			root := &cobra.Command{Use: "immich-go"}
			application := app.New(t.Context(), root)
			var logs bytes.Buffer
			application.SetLog(&app.Log{Logger: slog.New(slog.NewTextHandler(&logs, nil))})
			application.RegisterFlags(root.PersistentFlags())
			root.AddCommand(NewArchiveCommand(t.Context(), application))
			args := []string{"--concurrent-tasks", "1", "archive", "from-folder", "--write-to-folder", dest, input}
			if tc.dryRun {
				args = append([]string{"--dry-run"}, args...)
			}
			root.SetArgs(args)
			if err := root.ExecuteContext(t.Context()); err != nil {
				t.Fatal(err)
			}

			counts := application.FileProcessor().GetEventCounts()
			if tc.dryRun {
				if tc.existing {
					entries, err := os.ReadDir(dest)
					if err != nil || len(entries) != 1 || entries[0].Name() != "existing.txt" {
						t.Errorf("dry run changed the archive contents: %v, %v", entries, err)
					}
					content, err := os.ReadFile(sentinel)
					if err != nil || string(content) != "keep" {
						t.Errorf("dry run changed the existing file: %q, %v", content, err)
					}
				} else if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("dry run created the archive directory: %v", err)
				}
				if counts[fileevent.ProcessedFileArchived] != 0 || counts[fileevent.ProcessedArchivePlanned] != 1 ||
					!strings.Contains(logs.String(), "would archive file") || !application.FileProcessor().IsComplete() {
					t.Errorf("dry run should log a planned file without counting it as archived: %v\n%s", counts, &logs)
				}
				return
			}

			output := filepath.Join(dest, "2024", "2024-06", "photo.jpg")
			content, err := os.ReadFile(output)
			if err != nil || !bytes.Equal(content, photo.Bytes()) {
				t.Errorf("archived photo differs from source: %v", err)
			}
			if _, err := os.Stat(output + ".JSON"); err != nil {
				t.Errorf("missing archived sidecar: %v", err)
			}
			if counts[fileevent.ProcessedFileArchived] != 1 {
				t.Errorf("expected one archived file, got %v", counts)
			}
		})
	}
}
