package folder

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/simulot/immich-go/internal/assets"
	"github.com/simulot/immich-go/internal/fshelper"
	"github.com/simulot/immich-go/internal/fshelper/osfs"
)

func TestWriteAssetCreatesDirectoryOnceForConcurrentDistinctFiles(t *testing.T) {
	root := t.TempDir()
	fsys := osfs.DirFS(root)
	dest := &countingArchiveFS{FS: fsys, FSCanWrite: fsys.(fshelper.FSCanWrite), root: root}
	writer, err := NewLocalAssetWriter(dest)
	if err != nil {
		t.Fatal(err)
	}

	const totalAssets = 24
	const contents = "synthetic photo contents"
	source := fstest.MapFS{"photo.jpg": {Data: []byte(contents), Mode: 0o600}}
	date := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	start := make(chan struct{})
	var writes sync.WaitGroup
	for i := range totalAssets {
		writes.Go(func() {
			<-start
			asset := &assets.Asset{
				File:        fshelper.FSName(source, "photo.jpg"),
				CaptureDate: date,
			}
			asset.Base = fmt.Sprintf("photo-%d.jpg", i)
			defer func() {
				if err := asset.Close(); err != nil {
					t.Error(err)
				}
			}()
			if err := writer.WriteAsset(context.Background(), asset); err != nil {
				t.Errorf("write %s: %v", asset.Base, err)
				return
			}
			got, err := os.ReadFile(filepath.Join(root, "2026", "2026-12", asset.Base))
			if err != nil {
				t.Error(err)
			} else if string(got) != contents {
				t.Errorf("%s contents = %q", asset.Base, got)
			}
		})
	}
	close(start)
	writes.Wait()

	if calls := dest.mkdirCalls.Load(); calls != 1 {
		t.Errorf("directory creation called %d times, want 1", calls)
	}
}

var errCreateArchiveDirectory = errors.New("test archive directory creation failed")

func TestWriteAssetRetriesDirectoryCreation(t *testing.T) {
	root := t.TempDir()
	fsys := osfs.DirFS(root)
	dest := &countingArchiveFS{FS: fsys, FSCanWrite: fsys.(fshelper.FSCanWrite), root: root}
	dest.failNext.Store(true)
	writer, err := NewLocalAssetWriter(dest)
	if err != nil {
		t.Fatal(err)
	}
	source := fstest.MapFS{"photo.jpg": {Data: []byte("synthetic photo"), Mode: 0o600}}
	asset := &assets.Asset{
		File:     fshelper.FSName(source, "photo.jpg"),
		NameInfo: assets.NameInfo{Base: "photo.jpg"},
	}
	defer func() {
		if err := asset.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := writer.WriteAsset(t.Context(), asset); !errors.Is(err, errCreateArchiveDirectory) {
		t.Fatalf("first write error = %v, want the directory error", err)
	}
	if err := writer.WriteAsset(t.Context(), asset); err != nil {
		t.Fatalf("retry failed: %v", err)
	}
	if calls := dest.mkdirCalls.Load(); calls != 2 {
		t.Errorf("directory creation called %d times, want 2", calls)
	}
}

type countingArchiveFS struct {
	fs.FS
	fshelper.FSCanWrite
	root       string
	mkdirCalls atomic.Int32
	failNext   atomic.Bool
}

func (f *countingArchiveFS) MkdirAll(name string, perm fs.FileMode) error {
	f.mkdirCalls.Add(1)
	if f.failNext.Swap(false) {
		return errCreateArchiveDirectory
	}
	// Keep the first directory creation in flight while other writes enter.
	time.Sleep(25 * time.Millisecond)
	return os.MkdirAll(filepath.Join(f.root, name), perm)
}
