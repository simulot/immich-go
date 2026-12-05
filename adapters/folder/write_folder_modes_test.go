package folder

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"testing"
	"testing/fstest"

	"github.com/simulot/immich-go/internal/assets"
	"github.com/simulot/immich-go/internal/fshelper"
	"github.com/simulot/immich-go/internal/fshelper/osfs"
)

type archiveModeRecorder struct {
	fs.FS
	writer fshelper.FSCanWrite
	modes  map[string]fs.FileMode
}

func (r archiveModeRecorder) Mkdir(name string, perm fs.FileMode) error {
	return r.writer.Mkdir(name, perm)
}

func (r archiveModeRecorder) OpenFile(name string, flag int, perm fs.FileMode) (fshelper.WFile, error) {
	r.modes[path.Base(name)] = perm
	return r.writer.OpenFile(name, flag, perm)
}

func TestArchiveFileModes(t *testing.T) {
	// MapFS and the recorder exercise requested permission bits on Windows too.
	for _, tc := range []struct {
		name       string
		photo      fs.FileMode
		xmp        fs.FileMode
		wantPhoto  fs.FileMode
		wantXMP    fs.FileMode
		directStat bool
	}{
		{name: "private media also restricts its sidecars", photo: 0o600, xmp: 0o644, wantPhoto: 0o600, wantXMP: 0o600, directStat: true},
		{name: "stricter XMP remains private", photo: 0o644, xmp: 0o600, wantPhoto: 0o644, wantXMP: 0o600, directStat: true},
		{name: "permissive source is capped", photo: 0o777, xmp: 0o777, wantPhoto: 0o644, wantXMP: 0o644, directStat: true},
		{name: "source without direct stat uses the default", photo: 0o600, xmp: 0o600, wantPhoto: 0o644, wantXMP: 0o644},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var source fs.FS = fstest.MapFS{
				"private.jpg":     {Data: []byte("example image"), Mode: tc.photo},
				"private.jpg.xmp": {Data: []byte("example sidecar"), Mode: tc.xmp},
			}
			if !tc.directStat {
				source = struct{ fs.FS }{source}
			}
			dest := osfs.DirFS(t.TempDir())
			modes := make(map[string]fs.FileMode)
			writer := &LocalAssetWriter{
				WriteToFS:  archiveModeRecorder{FS: dest, writer: dest.(fshelper.FSCanWrite), modes: modes},
				createdDir: make(map[string]struct{}),
			}
			photo := &assets.Asset{
				File:            fshelper.FSName(source, "private.jpg"),
				NameInfo:        assets.NameInfo{Base: "private.jpg"},
				FromSideCar:     &assets.Metadata{File: fshelper.FSName(source, "private.jpg.xmp")},
				FromApplication: &assets.Metadata{FileName: "private.jpg"},
			}
			defer func() {
				if err := photo.Close(); err != nil {
					t.Error(err)
				}
			}()
			if err := writer.WriteAsset(t.Context(), photo); err != nil {
				t.Fatal(err)
			}
			for name, want := range map[string]fs.FileMode{
				"private.jpg":      tc.wantPhoto,
				"private.jpg.XMP":  tc.wantXMP,
				"private.jpg.JSON": tc.wantPhoto,
			} {
				if got := modes[name]; got != want {
					t.Errorf("%s create mode = %04o, want %04o", name, got, want)
				}
			}
		})
	}
}

func TestArchivePrivateFilesOnDisk(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not expose POSIX permission bits")
	}

	sourceDir := t.TempDir()
	for name, mode := range map[string]fs.FileMode{"photo.jpg": 0o600, "photo.jpg.xmp": 0o644} {
		file := filepath.Join(sourceDir, name)
		if err := os.WriteFile(file, []byte("example data"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(file, mode); err != nil {
			t.Fatal(err)
		}
	}
	// Compare with a private file created under the same umask as the archive.
	reference := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(reference, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(reference)
	if err != nil {
		t.Fatal(err)
	}
	want := info.Mode().Perm()
	source := osfs.DirFS(sourceDir)
	destDir := t.TempDir()
	writer := &LocalAssetWriter{WriteToFS: osfs.DirFS(destDir), createdDir: make(map[string]struct{})}
	photo := &assets.Asset{
		File:            fshelper.FSName(source, "photo.jpg"),
		NameInfo:        assets.NameInfo{Base: "photo.jpg"},
		FromSideCar:     &assets.Metadata{File: fshelper.FSName(source, "photo.jpg.xmp")},
		FromApplication: &assets.Metadata{FileName: "photo.jpg"},
	}
	defer func() {
		if err := photo.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := writer.WriteAsset(t.Context(), photo); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"photo.jpg", "photo.jpg.XMP", "photo.jpg.JSON"} {
		info, err := os.Stat(filepath.Join(destDir, "no-date", name))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s permissions = %04o, want %04o", name, got, want)
		}
	}
}
