package fromimmich

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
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

func TestGetAssetsAlbumLookups(t *testing.T) {
	for _, tt := range []struct {
		name        string
		noAlbumFlag bool
		albumIDs    []string
		wantNoAlbum bool
	}{
		{name: "default"},
		{name: "no album filter", noAlbumFlag: true, wantNoAlbum: true},
		{name: "explicit album overrides no album", noAlbumFlag: true, albumIDs: []string{"album"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			var albumRequests atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("POST /api/search/metadata", func(w http.ResponseWriter, r *http.Request) {
				var q immich.SearchMetadataQuery
				if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
					t.Errorf("decode search: %v", err)
					http.Error(w, "bad search", http.StatusBadRequest)
					return
				}
				if q.IsNotInAlbum != tt.wantNoAlbum || !slices.Equal(q.AlbumIds, tt.albumIDs) {
					t.Errorf("search filters = isNotInAlbum %t, albumIds %v; want %t, %v",
						q.IsNotInAlbum, q.AlbumIds, tt.wantNoAlbum, tt.albumIDs)
				}
				_, _ = io.WriteString(w, `{"assets":{"count":1,"total":1,"items":[
					{"id":"photo","ownerId":"owner","type":"IMAGE","originalFileName":"photo.jpg",
					 "isArchived":true,"fileModifiedAt":"2026-10-25T10:00:00.000Z","checksum":"YQ=="}
				],"nextPage":null}}`)
			})
			mux.HandleFunc("GET /api/assets/photo", func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, `{"id":"photo","ownerId":"owner","type":"IMAGE","originalFileName":"photo.jpg",
					"isArchived":true,"fileModifiedAt":"2026-10-25T10:00:00.000Z","checksum":"YQ==",
					"exifInfo":{"fileSizeInByte":1234,"rating":4,"description":"From the detail response"},
					"tags":[{"id":"tag","name":"Travel","value":"Travel"}]}`)
			})
			mux.HandleFunc("GET /api/albums", func(w http.ResponseWriter, r *http.Request) {
				albumRequests.Add(1)
				if id := r.URL.Query().Get("assetId"); id != "photo" {
					t.Errorf("requested albums for %q, want photo", id)
				}
				if tt.wantNoAlbum {
					_, _ = io.WriteString(w, `[]`)
					return
				}
				_, _ = io.WriteString(w, `[{"id":"album","albumName":"Trip","description":"October"}]`)
			})
			server := httptest.NewServer(mux)
			defer server.Close()

			client, err := immich.NewImmichClient(server.URL, "test-key")
			if err != nil {
				t.Fatal(err)
			}
			logger := slog.New(slog.DiscardHandler)
			fic := FromImmichCmd{
				OnlyArchived: true,
				OnlyNoAlbum:  tt.noAlbumFlag,
				albumIDs:     tt.albumIDs,
				app:          &app.Application{},
				client:       app.Client{Immich: client, User: immich.User{ID: "owner"}},
				ifs:          immichfs.NewImmichFS(ctx, server.URL, client),
				ic:           filenames.NewInfoCollector(time.UTC, filetypes.DefaultSupportedMedia),
				processor:    fileprocessor.New(assettracker.New(), fileevent.NewRecorder(logger)),
			}
			fic.app.SetLog(&app.Log{Logger: logger})

			groups := make(chan *assets.Group, 1)
			if err := fic.getAssets(ctx, groups); err != nil {
				t.Fatal(err)
			}
			if len(groups) != 1 {
				t.Fatalf("got %d groups, want 1", len(groups))
			}
			group := <-groups
			if len(group.Assets) != 1 {
				t.Fatalf("got %d assets, want 1", len(group.Assets))
			}
			asset := group.Assets[0]
			if asset.ID != "photo" || asset.FileSize != 1234 || asset.Rating != 4 || asset.Description != "From the detail response" {
				t.Errorf("asset lost detail metadata: %+v", asset)
			}
			if want := []assets.Tag{{Name: "Travel", Value: "Travel"}}; !slices.Equal(asset.Tags, want) {
				t.Errorf("tags = %+v, want %+v", asset.Tags, want)
			}
			var wantRequests int32
			var wantAlbums []assets.Album
			if !tt.wantNoAlbum {
				wantRequests = 1
				wantAlbums = []assets.Album{{Title: "Trip", Description: "October"}}
			}
			if got := albumRequests.Load(); got != wantRequests {
				t.Errorf("album requests = %d, want %d", got, wantRequests)
			}
			if !slices.Equal(asset.Albums, wantAlbums) {
				t.Errorf("albums = %+v, want %+v", asset.Albums, wantAlbums)
			}
		})
	}
}
