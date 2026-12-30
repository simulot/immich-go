package hash

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

type ChecksumCache struct {
	mu      sync.Mutex
	path    string
	entries map[string]string
	loaded  bool
}

func NewChecksumCache(path string) *ChecksumCache {
	return &ChecksumCache{path: path, entries: make(map[string]string)}
}

func DefaultChecksumCache() *ChecksumCache {
	defaultCacheOnce.Do(func() {
		dir, err := os.UserCacheDir()
		if err != nil {
			dir = os.TempDir()
		}
		dir = filepath.Join(dir, "immich-go")
		defaultChecksumCache = NewChecksumCache(filepath.Join(dir, "checksums-v1.json"))
	})
	return defaultChecksumCache
}

var (
	defaultCacheOnce     sync.Once
	defaultChecksumCache *ChecksumCache
)

func ChecksumCacheKey(fullName string, size int64, modTimeUnixNano int64) string {
	return fullName + "\x00" + strconv.FormatInt(size, 10) + "\x00" + strconv.FormatInt(modTimeUnixNano, 10)
}

func (c *ChecksumCache) Get(key string) (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.load()
	checksum, ok := c.entries[key]
	return checksum, ok
}

func (c *ChecksumCache) Put(key, checksum string) {
	if c == nil || key == "" || checksum == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.load()
	if c.entries[key] == checksum {
		return
	}
	c.entries[key] = checksum
	if c.path == "" {
		return
	}
	dir := filepath.Dir(c.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".checksums-*")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return
	}
	encoder := json.NewEncoder(tmp)
	if err := encoder.Encode(c.entries); err != nil {
		tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	_ = os.Rename(tmpName, c.path)
}

func (c *ChecksumCache) load() {
	if c.loaded {
		return
	}
	c.loaded = true
	if c.path == "" {
		return
	}
	data, err := os.ReadFile(c.path)
	if err != nil {
		return
	}
	_ = json.Unmarshal(data, &c.entries)
}
