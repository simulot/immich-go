package hash

import (
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"go.etcd.io/bbolt"
)

var checksumBucket = []byte("checksums")

const maxChecksumCacheEntries = 100000

type ChecksumCache struct {
	mu   sync.Mutex
	path string
	db   *bbolt.DB
}

var openChecksumDBs sync.Map

func NewChecksumCache(path string) *ChecksumCache {
	cache := &ChecksumCache{path: path}
	if path == "" {
		return cache
	}
	if db, ok := openChecksumDBs.Load(path); ok {
		cache.db = db.(*bbolt.DB)
		return cache
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return cache
	}
	db, err := bbolt.Open(path, 0o600, &bbolt.Options{Timeout: time.Second})
	if err != nil {
		return cache
	}
	actual, loaded := openChecksumDBs.LoadOrStore(path, db)
	if loaded {
		_ = db.Close()
		cache.db = actual.(*bbolt.DB)
	} else {
		cache.db = db
	}
	return cache
}

func DefaultChecksumCache() *ChecksumCache {
	defaultCacheOnce.Do(func() {
		dir, err := os.UserCacheDir()
		if err != nil {
			dir = os.TempDir()
		}
		dir = filepath.Join(dir, "immich-go")
		defaultChecksumCache = NewChecksumCache(filepath.Join(dir, "checksums-v1.db"))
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
	if c == nil || c.db == nil || key == "" {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var checksum string
	err := c.db.View(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket(checksumBucket)
		if bucket == nil {
			return nil
		}
		value := bucket.Get([]byte(key))
		if value != nil {
			checksum = string(value)
		}
		return nil
	})
	return checksum, err == nil && checksum != ""
}

func (c *ChecksumCache) Put(key, checksum string) {
	if c == nil || c.db == nil || key == "" || checksum == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.db.Update(func(tx *bbolt.Tx) error {
		bucket, err := tx.CreateBucketIfNotExists(checksumBucket)
		if err != nil {
			return err
		}
		if existing := bucket.Get([]byte(key)); existing != nil && string(existing) == checksum {
			return nil
		}
		if err := bucket.Put([]byte(key), []byte(checksum)); err != nil {
			return err
		}
		if bucket.Stats().KeyN <= maxChecksumCacheEntries {
			return nil
		}
		cursor := bucket.Cursor()
		for key, _ := cursor.First(); key != nil && bucket.Stats().KeyN > maxChecksumCacheEntries; key, _ = cursor.Next() {
			_ = cursor.Delete()
		}
		return nil
	})
}
