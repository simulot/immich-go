package httptrace

import (
	"bytes"
	"io"
	"mime"
	"strings"
	"sync"
)

// bufferPool reuses bytes.Buffer instances to reduce allocations
var bufferPool = sync.Pool{
	New: func() interface{} {
		return &bytes.Buffer{}
	},
}

type dumpReader struct {
	lock      sync.RWMutex
	rc        io.ReadCloser
	limit     int
	buffer    *bytes.Buffer
	multipart *multipartDump
	truncated bool
	closed    sync.WaitGroup
	done      bool // Track if buffer has been returned to pool
}

func newDumpReader(rc io.ReadCloser, contentType string) *dumpReader {
	dr := &dumpReader{rc: rc}
	dr.closed.Add(1)

	mediaType, params, err := mime.ParseMediaType(contentType)
	if err == nil && strings.HasPrefix(mediaType, "multipart/") {
		dr.multipart = newMultipartDump(params["boundary"])
		return dr
	}

	if err != nil || mediaType != jsonMediaType {
		dr.limit = binaryDumpSize
	}
	dr.buffer = bufferPool.Get().(*bytes.Buffer)
	dr.buffer.Reset()
	return dr
}

func (dr *dumpReader) Read(p []byte) (int, error) {
	// First read from the underlying reader without holding the lock
	n, err := dr.rc.Read(p)
	if dr.multipart != nil {
		if n > 0 {
			// A finished or malformed trace must not interrupt the original stream.
			_, _ = dr.multipart.writer.Write(p[:n])
		}
		return n, err
	}

	if n > 0 && !dr.done {
		// Only acquire lock if we have data to write and haven't returned buffer yet
		dr.lock.Lock()
		if !dr.done && dr.buffer != nil {
			if dr.limit <= 0 {
				// No limit - write all data
				dr.buffer.Write(p[:n])
			} else {
				// Check if we still have space in buffer
				remaining := dr.limit - dr.buffer.Len()
				if remaining > 0 {
					writeSize := min(remaining, n)
					dr.buffer.Write(p[:writeSize])
				} else if !dr.truncated {
					// Mark as truncated only once
					dr.truncated = true
				}
			}
		}
		dr.lock.Unlock()
	}

	return n, err
}

func (dr *dumpReader) Close() error {
	defer dr.closed.Done()
	if dr.multipart != nil {
		defer dr.multipart.writer.Close()
	}
	return dr.rc.Close()
}

// Done returns the buffer to the pool for reuse
// This should be called after you're done using the buffer data
func (dr *dumpReader) Done() {
	dr.lock.Lock()
	defer dr.lock.Unlock()

	if !dr.done && dr.buffer != nil {
		bufferPool.Put(dr.buffer)
		dr.buffer = nil
		dr.done = true
	}
}

// Bytes returns the buffered data (safe for concurrent access)
func (dr *dumpReader) Bytes() []byte {
	dr.lock.RLock()
	defer dr.lock.RUnlock()

	if dr.buffer == nil {
		return nil
	}
	return dr.buffer.Bytes()
}

// Truncated returns whether the buffer was truncated (safe for concurrent access)
func (dr *dumpReader) Truncated() bool {
	dr.lock.RLock()
	defer dr.lock.RUnlock()
	return dr.truncated
}
