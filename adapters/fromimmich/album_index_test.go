package fromimmich

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/simulot/immich-go/app"
	"github.com/simulot/immich-go/immich"
	"github.com/simulot/immich-go/internal/assets"
	"github.com/simulot/immich-go/internal/assettracker"
	"github.com/simulot/immich-go/internal/fileevent"
	"github.com/simulot/immich-go/internal/filenames"
	"github.com/simulot/immich-go/internal/fileprocessor"
	"github.com/simulot/immich-go/internal/filetypes"
	"github.com/simulot/immich-go/internal/immichfs"
)

func TestGetAssetsBulkAlbumMembership(t *testing.T) {
	for _, tt := range []struct {
		name                string
		version             string
		incomplete          bool
		albumReadDenied     bool
		filtered            bool
		wantLists, wantBulk int32
		wantLookups         int32
	}{
		{name: "owned and shared albums", version: "3.0.0", wantLists: 1, wantBulk: 3, wantLookups: 1},
		{name: "incomplete index falls back", version: "3.0.0", incomplete: true, wantLists: 1, wantBulk: 2, wantLookups: 7},
		{name: "album search access denied falls back", version: "3.0.0", albumReadDenied: true, wantLists: 1, wantBulk: 1, wantLookups: 7},
		{name: "older album list covers owned albums only", version: "2.0.0", wantLookups: 7},
		{name: "filtered search avoids building an index", version: "3.0.0", filtered: true, wantLookups: 7},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			const archived = `"id":"photo","ownerId":"owner","type":"IMAGE","originalFileName":"photo.jpg",
				"fileModifiedAt":"2026-10-25T10:00:00.000Z","checksum":"YQ==","visibility":"archive","isArchived":true`
			const hidden = `"id":"hidden","ownerId":"owner","type":"IMAGE","originalFileName":"hidden.jpg","visibility":"hidden"`
			const searchExifAndTags = `"exifInfo":{"fileSizeInByte":1234,"rating":4,"dateTimeOriginal":"2026-10-25T10:00:00.000+00:00"},"tags":[{"id":"tag","value":"Travel"}]`
			const shared = `{"id":"shared","albumName":"Shared Trip","description":"October","shared":true,"assetCount":2}`
			const owned = `{"id":"owned","albumName":"Own Trip","description":"November","shared":false,"assetCount":1}`
			const empty = `{"id":"empty","albumName":"Empty","assetCount":0}`
			metadataByID := map[string]string{"photo": archived, "hidden": hidden}
			archiveItems := []string{"{" + archived + "," + searchExifAndTags + "}"}
			for i := 1; i <= 5; i++ {
				id := fmt.Sprintf("other-%d", i)
				row := fmt.Sprintf(`"id":%q,"ownerId":"owner","type":"IMAGE","originalFileName":%q,
					"visibility":"archive","isArchived":true`, id, id+".jpg")
				metadataByID[id] = row
				archiveItems = append(archiveItems, "{"+row+"}")
			}
			var lists, bulk, lookups, details atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/server/about", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, `{"version":%q}`, tt.version)
			})
			mux.HandleFunc("GET /api/albums", func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Query().Get("assetId") {
				case "":
					lists.Add(1)
					_, _ = io.WriteString(w, "["+shared+","+owned+","+empty+"]")
				case "photo":
					lookups.Add(1)
					_, _ = io.WriteString(w, "["+shared+","+owned+"]")
				case "hidden":
					lookups.Add(1)
					_, _ = io.WriteString(w, "["+shared+"]")
				default:
					lookups.Add(1)
					_, _ = io.WriteString(w, "[]")
				}
			})
			mux.HandleFunc("POST /api/search/metadata", func(w http.ResponseWriter, r *http.Request) {
				var q immich.SearchMetadataQuery
				if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
					t.Error(err)
					http.Error(w, "bad search", http.StatusBadRequest)
					return
				}
				items, nextPage := "", "null"
				if len(q.AlbumIds) != 0 {
					bulk.Add(1)
					if tt.albumReadDenied {
						http.Error(w, "album search denied", http.StatusForbidden)
						return
					}
					items = `{"id":"photo","visibility":"archive"}`
					if q.AlbumIds[0] == "shared" && q.Page == 1 {
						nextPage = `"2"`
					}
					if q.Page == 2 {
						items = `{"id":"contributed-by-another-user","visibility":"timeline"}`
						if tt.incomplete {
							items = `{"id":"hidden","visibility":"hidden"}`
						}
					}
				} else if q.TrashedAfter == "" {
					switch q.Visibility {
					case assets.VisibilityArchive:
						items = strings.Join(archiveItems, ",")
					case assets.VisibilityHidden:
						items = "{" + hidden + "}"
					}
				}
				_, _ = fmt.Fprintf(w, `{"assets":{"items":[%s],"nextPage":%s}}`, items, nextPage)
			})
			mux.HandleFunc("GET /api/assets/{id}", func(w http.ResponseWriter, r *http.Request) {
				details.Add(1)
				metadata := metadataByID[r.PathValue("id")]
				_, _ = io.WriteString(w, "{"+metadata+","+searchExifAndTags+"}")
			})
			server := httptest.NewServer(mux)
			defer server.Close()
			client, err := immich.NewImmichClient(server.URL, "test-key")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := client.GetAboutInfo(ctx); err != nil {
				t.Fatal(err)
			}

			logger := slog.New(slog.DiscardHandler)
			fic := FromImmichCmd{
				app:       &app.Application{},
				client:    app.Client{Immich: client, User: immich.User{ID: "owner"}},
				ifs:       immichfs.NewImmichFS(ctx, server.URL, client),
				ic:        filenames.NewInfoCollector(time.UTC, filetypes.DefaultSupportedMedia),
				processor: fileprocessor.New(assettracker.New(), fileevent.NewRecorder(logger)),
			}
			fic.app.SetLog(&app.Log{Logger: logger})
			if tt.filtered {
				fic.Make = "camera"
			}
			groups := make(chan *assets.Group, 7)
			if err := fic.getAssets(ctx, groups); err != nil {
				t.Fatal(err)
			}
			if len(groups) != 7 {
				t.Fatalf("got %d groups, want 7", len(groups))
			}
			close(groups)
			for group := range groups {
				asset := group.Assets[0]
				var wantAlbums []assets.Album
				if asset.ID == "photo" {
					wantAlbums = []assets.Album{{Title: "Shared Trip", Description: "October"}, {Title: "Own Trip", Description: "November"}}
				}
				if asset.ID == "hidden" {
					wantAlbums = []assets.Album{{Title: "Shared Trip", Description: "October"}}
				}
				if !slices.Equal(asset.Albums, wantAlbums) {
					t.Errorf("asset %q albums = %+v, want %+v", asset.ID, asset.Albums, wantAlbums)
				}
				if asset.FileSize != 1234 || asset.Rating != 4 || !slices.Equal(asset.Tags, []assets.Tag{{Value: "Travel"}}) ||
					!asset.CaptureDate.Equal(time.Date(2026, 10, 25, 10, 0, 0, 0, time.UTC)) {
					t.Errorf("asset %q lost tags or metadata", asset.ID)
				}
			}
			if l, b, a := lists.Load(), bulk.Load(), lookups.Load(); l != tt.wantLists || b != tt.wantBulk || a != tt.wantLookups {
				t.Errorf("list, index pages, per-asset album requests = %d, %d, %d; want %d, %d, %d",
					l, b, a, tt.wantLists, tt.wantBulk, tt.wantLookups)
			}
			if got := details.Load(); got != 6 {
				t.Errorf("asset detail requests = %d, want 6", got)
			}
		})
	}
}
