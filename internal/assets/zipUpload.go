package assets

import (
	zipname "github.com/simulot/immich-go/internal/fshelper/zipName"
	"golang.org/x/sync/semaphore"
)

const (
	maxZIPUploadEntryBytes = 4 << 20
	maxZIPUploadBytes      = 32 << 20
)

var zipUploadBudget = semaphore.NewWeighted(maxZIPUploadBytes)

// PrepareZIPUpload retains a small ZIP entry while computing its checksum.
// The caller must Close the asset even if the checksum matches a duplicate.
// Ineligible assets are left for the normal checksum path.
func (a *Asset) PrepareZIPUpload() error {
	if a.Checksum != "" || a.FileSize <= 0 || a.FileSize > maxZIPUploadEntryBytes {
		return nil
	}
	if _, ok := a.File.FS().(*zipname.ZipReadCloser); !ok {
		return nil
	}
	size := int64(a.FileSize)
	if !zipUploadBudget.TryAcquire(size) {
		return nil
	}
	defer func() {
		if a.zipUploadBytes == nil {
			zipUploadBudget.Release(size)
		}
	}()

	capture := zipUploadCapture{data: make([]byte, 0, a.FileSize)}
	if _, err := a.getChecksum(&capture); err != nil {
		return err
	}
	if !capture.overflow {
		a.zipUploadBytes = capture.data
	}
	return nil
}

func (a *Asset) releaseZIPUploadBytes() {
	if a.zipUploadBytes != nil {
		size := int64(cap(a.zipUploadBytes))
		a.zipUploadBytes = nil
		zipUploadBudget.Release(size)
	}
}

type zipUploadCapture struct {
	data     []byte
	overflow bool
}

func (c *zipUploadCapture) Write(p []byte) (int, error) {
	if len(p) > cap(c.data)-len(c.data) {
		c.overflow = true
	}
	if !c.overflow {
		c.data = append(c.data, p...)
	}
	// Continue hashing the entire file even when its size rules out reuse.
	return len(p), nil
}
