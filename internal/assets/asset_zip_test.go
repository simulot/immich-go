package assets

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto/sha1"
	"encoding/base64"
	"io"
	"testing"

	"github.com/simulot/immich-go/internal/fshelper"
	zipname "github.com/simulot/immich-go/internal/fshelper/zipName"
)

const zipTestMember = "synthetic.jpg"

func zipTestArchive(t testing.TB, payload []byte) []byte {
	t.Helper()
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	entry, err := writer.Create(zipTestMember)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

func TestPreparedZIPUploadReusesAndReleasesBuffer(t *testing.T) {
	t.Setenv("IMMICHGO_TEMPDIR", t.TempDir())
	payload := []byte("compressed upload fixture")
	archive := zipTestArchive(t, payload)
	reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	var opens int
	reader.RegisterDecompressor(zip.Deflate, func(r io.Reader) io.ReadCloser {
		opens++
		return flate.NewReader(r)
	})
	file := fshelper.FSName(&zipname.ZipReadCloser{Reader: reader}, zipTestMember)
	reserved := int64(maxZIPUploadBytes - len(payload))
	if !zipUploadBudget.TryAcquire(reserved) {
		t.Fatal("could not reserve the test's share of the upload buffer")
	}
	t.Cleanup(func() { zipUploadBudget.Release(reserved) })
	first := &Asset{File: file, FileSize: len(payload)}
	t.Cleanup(func() { _ = first.Close() })
	if err := first.PrepareZIPUpload(); err != nil {
		t.Fatal(err)
	}
	second := &Asset{File: file, FileSize: len(payload)}
	t.Cleanup(func() { _ = second.Close() })
	if err := second.PrepareZIPUpload(); err != nil {
		t.Fatal(err)
	}
	if opens != 1 {
		t.Fatalf("preparing over budget opened %d ZIP readers, want 1", opens)
	}
	for range 2 {
		f, err := first.OpenFile()
		if err != nil {
			t.Fatal(err)
		}
		got, readErr := io.ReadAll(f)
		closeErr := f.Close()
		if readErr != nil || closeErr != nil || !bytes.Equal(got, payload) {
			t.Fatalf("reopened upload read returned %q, read err = %v, close err = %v", got, readErr, closeErr)
		}
	}
	if opens != 1 {
		t.Fatalf("two upload reads opened %d ZIP readers, want 1", opens)
	}
	if err := second.PrepareZIPUpload(); err != nil {
		t.Fatal(err)
	}
	if opens != 2 {
		t.Errorf("cache creation did not release its buffer budget, opens = %d, want 2", opens)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	third := &Asset{File: file, FileSize: len(payload)}
	t.Cleanup(func() { _ = third.Close() })
	if err := third.PrepareZIPUpload(); err != nil {
		t.Fatal(err)
	}
	if opens != 3 {
		t.Errorf("closing a checksum-only asset did not release its buffer budget, opens = %d, want 3", opens)
	}
}

func BenchmarkZIPAssetDecompression(b *testing.B) {
	payload := bytes.Repeat([]byte("0123456789abcdef"), 4096)
	archive := zipTestArchive(b, payload)
	sum := sha1.Sum(payload)
	wantChecksum := base64.StdEncoding.EncodeToString(sum[:])

	for _, tc := range []struct {
		name        string
		uploadReads int
		prepare     bool
	}{
		{name: "checksum_only"},
		{name: "checksum_and_upload_read", uploadReads: 1},
		{name: "checksum_and_two_upload_reads", uploadReads: 2},
		{name: "prepared_and_two_upload_reads", uploadReads: 2, prepare: true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.Setenv("IMMICHGO_TEMPDIR", b.TempDir())
			reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
			if err != nil {
				b.Fatal(err)
			}
			var opens, inflatedBytes int64
			reader.RegisterDecompressor(zip.Deflate, func(r io.Reader) io.ReadCloser {
				opens++
				return &countingZIPInflater{ReadCloser: flate.NewReader(r), inflatedBytes: &inflatedBytes}
			})
			file := fshelper.FSName(&zipname.ZipReadCloser{Reader: reader}, zipTestMember)

			for b.Loop() {
				func() {
					a := &Asset{File: file, FileSize: len(payload)}
					defer func() {
						if err := a.Close(); err != nil {
							b.Fatal(err)
						}
					}()
					if tc.prepare {
						if err := a.PrepareZIPUpload(); err != nil {
							b.Fatal(err)
						}
					}
					checksum, err := a.GetChecksum()
					if err != nil || checksum != wantChecksum {
						b.Fatalf("checksum = %q, err = %v; want %q", checksum, err, wantChecksum)
					}

					for range tc.uploadReads {
						f, err := a.OpenFile()
						if err != nil {
							b.Fatal(err)
						}
						got, readErr := io.ReadAll(f)
						closeErr := f.Close()
						if readErr != nil || closeErr != nil || !bytes.Equal(got, payload) {
							b.Fatalf("upload read returned %d bytes, read err = %v, close err = %v", len(got), readErr, closeErr)
						}
					}
				}()
			}

			b.ReportMetric(float64(opens)/float64(b.N), "decompressions/op")
			b.ReportMetric(float64(inflatedBytes)/float64(b.N), "inflated-B/op")
		})
	}
}

type countingZIPInflater struct {
	io.ReadCloser
	inflatedBytes *int64
}

func (r *countingZIPInflater) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	*r.inflatedBytes += int64(n)
	return n, err
}
