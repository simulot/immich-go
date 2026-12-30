package assets

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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

}

func Benchmark2500ExistingFileChecksums(b *testing.B) {
	dir := b.TempDir()
	names := make([]string, 2500)
	content := bytes.Repeat([]byte("existing photo"), 1024)
	for i := range names {
		name := fmt.Sprintf("photo-%04d.jpg", i)
		names[i] = name
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			b.Fatal(err)
		}
	}
	fsys := os.DirFS(dir)
	cachePath := filepath.Join(b.TempDir(), "checksums.json")

	b.Run("cold", func(b *testing.B) {
		for range b.N {
			cache := hash.NewChecksumCache(filepath.Join(b.TempDir(), "cold.json"))
			for _, name := range names {
				asset := &Asset{
					File:          fshelper.FSName(fsys, name),
					checksumCache: cache,
				}
				if _, err := asset.GetChecksum(); err != nil {
					b.Fatal(err)
				}
			}
		}
	})

	cache := hash.NewChecksumCache(cachePath)
	for _, name := range names {
		asset := &Asset{File: fshelper.FSName(fsys, name), checksumCache: cache}
		if _, err := asset.GetChecksum(); err != nil {
			b.Fatal(err)
		}
	}

	b.Run("warm-persistent", func(b *testing.B) {
		for range b.N {
			warmCache := hash.NewChecksumCache(cachePath)
			for _, name := range names {
				asset := &Asset{
					File:          fshelper.FSName(fsys, name),
					checksumCache: warmCache,
				}
				if _, err := asset.GetChecksum(); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
}
