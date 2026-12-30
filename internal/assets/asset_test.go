package assets

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/simulot/immich-go/internal/fshelper"
	"github.com/simulot/immich-go/internal/fshelper/hash"
)

type countingMapFS struct {
	fstest.MapFS
	opens atomic.Int32
}

func (c *countingMapFS) Open(name string) (fs.File, error) {
	c.opens.Add(1)
	return c.MapFS.Open(name)
}

type countingFS struct {
	fsys  fs.FS
	opens atomic.Int64
}

func (c *countingFS) Open(name string) (fs.File, error) {
	c.opens.Add(1)
	return c.fsys.Open(name)
}

func TestGetChecksumStagesVirtualFileOnlyOnce(t *testing.T) {
	content := []byte("photo bytes")
	fsys := &countingMapFS{MapFS: fstest.MapFS{
		"photo.jpg": &fstest.MapFile{Data: content},
	}}
	asset := &Asset{File: fshelper.FSName(fsys, "photo.jpg")}

	checksum, err := asset.GetChecksum()
	if err != nil {
		t.Fatalf("GetChecksum: %v", err)
	}
	expected, err := hash.Base64Encode(hash.GetSHA1Hash(bytes.NewReader(content)))
	if err != nil {
		t.Fatalf("calculate expected checksum: %v", err)
	}
	if checksum != expected {
		t.Fatalf("checksum = %q, want %q", checksum, expected)
	}

	if got := fsys.opens.Load(); got != 1 {
		t.Fatalf("source opens after GetChecksum = %d, want 1", got)
	}
	if asset.Checksum != checksum || checksum == "" {
		t.Fatalf("cached checksum = %q, want non-empty matching %q", asset.Checksum, checksum)
	}

	f, err := asset.OpenFile()
	if err != nil {
		t.Fatalf("OpenFile after GetChecksum: %v", err)
	}
	got, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("read staged file: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close staged file: %v", err)
	}
	if got := fsys.opens.Load(); got != 1 {
		t.Fatalf("source opens after OpenFile = %d, want 1", got)
	}
	if string(got) != string(content) {
		t.Fatalf("staged bytes = %q, want %q", got, content)
	}
	if err := asset.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func new2500AssetZIP(t testing.TB) (*countingFS, []string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 2500)
	content := bytes.Repeat([]byte("existing photo"), 128)
	for i := range names {
		name := fmt.Sprintf("photo-%04d.jpg", i)
		names[i] = name
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	return &countingFS{fsys: zr}, names
}

func Benchmark2500ExistingZIPAssets(b *testing.B) {
	fsys, names := new2500AssetZIP(b)

	b.Run("without-patch-double-read", func(b *testing.B) {
		for range b.N {
			fsys.opens.Store(0)
			for _, name := range names {
				// Duplicate check hashes the virtual file.
				f, err := fsys.Open(name)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := hash.GetSHA1Hash(f); err != nil {
					b.Fatal(err)
				}
				if err := f.Close(); err != nil {
					b.Fatal(err)
				}

				// The old upload path then reads the entry again to stage it.
				f, err = fsys.Open(name)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := io.Copy(io.Discard, f); err != nil {
					b.Fatal(err)
				}
				if err := f.Close(); err != nil {
					b.Fatal(err)
				}
			}
		}
	})

	b.Run("with-patch-single-read", func(b *testing.B) {
		for range b.N {
			fsys.opens.Store(0)
			for _, name := range names {
				asset := &Asset{File: fshelper.FSName(fsys, name)}
				if _, err := asset.GetChecksum(); err != nil {
					b.Fatal(err)
				}
				if _, err := asset.OpenFile(); err != nil {
					b.Fatal(err)
				}
				if err := asset.Close(); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
}

func Test2500ExistingZIPAssetsWithPatchReadsEachEntryOnce(t *testing.T) {
	fsys, names := new2500AssetZIP(t)
	for _, name := range names {
		asset := &Asset{File: fshelper.FSName(fsys, name)}
		if _, err := asset.GetChecksum(); err != nil {
			t.Fatal(err)
		}
		if _, err := asset.OpenFile(); err != nil {
			t.Fatal(err)
		}
		if err := asset.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if got := fsys.opens.Load(); got != int64(len(names)) {
		t.Fatalf("source opens = %d, want %d", got, len(names))
	}
}
