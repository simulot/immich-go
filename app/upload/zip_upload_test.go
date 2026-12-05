package upload

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/simulot/immich-go/app"
	"github.com/simulot/immich-go/immich"
	"github.com/simulot/immich-go/internal/assets"
	"github.com/simulot/immich-go/internal/fileevent"
	"github.com/simulot/immich-go/internal/fshelper"
	zipname "github.com/simulot/immich-go/internal/fshelper/zipName"
)

func TestHandleAssetZIPDecompression(t *testing.T) {
	const member = "synthetic.jpg"
	payload := bytes.Repeat([]byte("0123456789abcdef"), 4096)
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	entry, err := writer.Create(member)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha1.Sum(payload)
	wantChecksum := base64.StdEncoding.EncodeToString(sum[:])
	for _, tt := range []struct {
		name              string
		size              int
		duplicate, dryRun bool
		failUpload        bool
		decompressions    int32
		uploads           int32
	}{
		{name: "small new entry", size: len(payload), decompressions: 1, uploads: 1},
		{name: "failed upload cleans cache", size: len(payload), failUpload: true, decompressions: 1, uploads: 1},
		{name: "understated size falls back", size: 10, decompressions: 2, uploads: 1},
		{name: "over limit falls back", size: 16 << 20, decompressions: 2, uploads: 1},
		{name: "duplicate remains checksum only", size: len(payload), duplicate: true, decompressions: 1},
		{name: "dry run remains checksum only", size: len(payload), dryRun: true, decompressions: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tempDir := t.TempDir()
			t.Setenv("IMMICHGO_TEMPDIR", tempDir)
			reader, err := zip.NewReader(bytes.NewReader(archive.Bytes()), int64(archive.Len()))
			if err != nil {
				t.Fatal(err)
			}
			var decompressions, uploads atomic.Int32
			reader.RegisterDecompressor(zip.Deflate, func(r io.Reader) io.ReadCloser {
				decompressions.Add(1)
				return flate.NewReader(r)
			})

			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/users/me", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"id":"owner"}`)
			})
			mux.HandleFunc("GET /api/server/media-types", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"image":[".jpg"]}`)
			})
			mux.HandleFunc("POST /api/assets", func(w http.ResponseWriter, r *http.Request) {
				uploads.Add(1)
				if got := r.Header.Get("x-immich-checksum"); got != wantChecksum {
					t.Errorf("checksum header = %q, want %q", got, wantChecksum)
				}
				if err := r.ParseMultipartForm(int64(len(payload)) * 2); err != nil {
					t.Error(err)
					http.Error(w, "bad multipart", http.StatusBadRequest)
					return
				}
				defer func() {
					if err := r.MultipartForm.RemoveAll(); err != nil {
						t.Error(err)
					}
				}()
				f, header, err := r.FormFile("assetData")
				if err != nil {
					t.Error(err)
					http.Error(w, "missing asset", http.StatusBadRequest)
					return
				}
				defer f.Close()
				got, err := io.ReadAll(f)
				if err != nil || header.Filename != member || !bytes.Equal(got, payload) {
					t.Errorf("uploaded %s, %d bytes, err %v", header.Filename, len(got), err)
				}
				if tt.failUpload {
					http.Error(w, "upload rejected", http.StatusBadRequest)
					return
				}
				_, _ = io.WriteString(w, `{"id":"uploaded","status":"created"}`)
			})
			server := httptest.NewServer(mux)
			defer server.Close()
			client, err := immich.NewImmichClient(server.URL, "test-key", immich.OptionDryRun(tt.dryRun))
			if err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			if _, err := client.ValidateConnection(ctx); err != nil {
				t.Fatal(err)
			}

			cmd, _ := newTestUpCmd(t)
			cmd.client.Immich, cmd.client.DryRun = client, tt.dryRun
			cmd.app.SetLog(&app.Log{Logger: slog.New(slog.DiscardHandler)})
			t.Cleanup(cmd.albumsCache.Close)
			t.Cleanup(cmd.tagsCache.Close)
			if tt.duplicate {
				cmd.assetIndex.addImmichAsset(&immich.Asset{ID: "duplicate", Checksum: wantChecksum, OriginalFileName: member})
			}
			a := &assets.Asset{
				File:             fshelper.FSName(&zipname.ZipReadCloser{Reader: reader}, member),
				FileSize:         tt.size,
				OriginalFileName: member,
			}
			cmd.app.FileProcessor().RecordAssetDiscovered(ctx, a.File, int64(a.FileSize), fileevent.DiscoveredImage)
			if err := cmd.handleAsset(ctx, a, nil); (err != nil) != tt.failUpload {
				t.Fatalf("handleAsset err = %v, want failure = %t", err, tt.failUpload)
			}
			if got := a.Checksum; got != wantChecksum {
				t.Errorf("asset checksum = %q, want %q", got, wantChecksum)
			}
			if got := decompressions.Load(); got != tt.decompressions {
				t.Errorf("ZIP decompressions = %d, want %d", got, tt.decompressions)
			}
			if got := uploads.Load(); got != tt.uploads {
				t.Errorf("HTTP uploads = %d, want %d", got, tt.uploads)
			}
			if tt.duplicate && a.ID != "duplicate" {
				t.Errorf("duplicate linked to ID %q", a.ID)
			}
			cacheDir := filepath.Join(tempDir, "immich-go", "temp")
			files, err := os.ReadDir(cacheDir)
			if tt.uploads == 0 && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("checksum-only asset created a temp directory: %v", err)
			}
			if tt.uploads != 0 && (err != nil || len(files) != 0) {
				t.Errorf("upload cache directory not empty: %v, %v", files, err)
			}
		})
	}
}
