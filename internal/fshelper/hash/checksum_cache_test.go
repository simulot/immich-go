package hash

import (
	"path/filepath"
	"testing"
)

func TestChecksumCachePersistsAcrossInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "checksums.json")
	key := ChecksumCacheKey("/photos/photo.jpg", 1234, 5678)

	first := NewChecksumCache(path)
	first.Put(key, "checksum")

	second := NewChecksumCache(path)
	if got, ok := second.Get(key); !ok || got != "checksum" {
		t.Fatalf("Get(%q) = %q, %t; want checksum, true", key, got, ok)
	}
}
