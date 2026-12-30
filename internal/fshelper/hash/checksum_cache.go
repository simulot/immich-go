package hash

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

type checksumRecord struct {
	Key      string `json:"key"`
	Checksum string `json:"checksum"`
}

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
		defaultChecksumCache = NewChecksumCache(filepath.Join(dir, "checksums-v1.jsonl"))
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
	f, err := os.OpenFile(c.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_ = json.NewEncoder(f).Encode(checksumRecord{Key: key, Checksum: checksum})
}

func (c *ChecksumCache) load() {
	if c.loaded {
		return
	}
	c.loaded = true
	if c.path == "" {
		return
	}
	f, err := os.Open(c.path)
	if err != nil {
		return
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var record checksumRecord
		if json.Unmarshal(scanner.Bytes(), &record) != nil || record.Key == "" || record.Checksum == "" {
			continue
		}
		c.entries[record.Key] = record.Checksum
	}
}
