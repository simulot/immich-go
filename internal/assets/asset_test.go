package assets

import (
	"bytes"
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
