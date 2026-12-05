package upload

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/simulot/immich-go/immich"
	"github.com/simulot/immich-go/internal/assets"
	"github.com/simulot/immich-go/internal/assets/cache"
	"github.com/simulot/immich-go/internal/fshelper"
)

func TestUploadKeepsSameTitleAlbumsSeparate(t *testing.T) {
	const (
		first  = "b84e16f7-bcab-4325-9d47-bc8f90163453"
		second = "f370e5b3-1a86-4962-9c39-c84299795884"
		third  = "36254177-86a3-4f13-95aa-96612ab64ad2"
		newID  = "bcae4403-96f2-4cfd-a11c-1d1cf98d5609"
	)
	serverAlbums := []immich.AlbumSimplified{
		{ID: first, AlbumName: "foo"},
		{ID: second, AlbumName: "foo"},
		{ID: third, AlbumName: "foo"},
	}
	members := map[string]string{
		first:  "b988a509-87ff-4a2d-b452-c22444fd6039",
		second: "d7c3d6c6-b853-40fa-be6d-a5a2a57a0d32",
		third:  "141cf6de-19e9-4a70-9950-a3fc7090d578",
	}

	for _, tt := range []struct {
		name    string
		targets []assets.Album
		assetID string
		want    string
	}{
		{name: "no album requested", assetID: newID},
		{name: "unrelated album", targets: []assets.Album{{Title: "bar"}}, assetID: newID, want: "bar"},
		{name: "known destination ID", targets: []assets.Album{{ID: second, Title: "foo"}}, assetID: newID, want: second},
		{name: "already in destination album", targets: []assets.Album{{ID: second, Title: "foo"}}, assetID: members[second]},
		{name: "title only", targets: []assets.Album{{Title: "foo"}}, assetID: newID, want: first},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			writes := map[string][]string{}
			record := func(target string, ids []string) {
				mu.Lock()
				defer mu.Unlock()
				writes[target] = append(writes[target], ids...)
			}
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/albums":
					_ = json.NewEncoder(w).Encode(serverAlbums)
				case r.Method == http.MethodPost && r.URL.Path == "/api/search/metadata":
					var query immich.SearchMetadataQuery
					if err := json.NewDecoder(r.Body).Decode(&query); err != nil || len(query.AlbumIds) != 1 {
						t.Errorf("unexpected album membership query: %+v, %v", query, err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					_, _ = fmt.Fprintf(w, `{"assets":{"items":[{"id":%q}]}}`, members[query.AlbumIds[0]])
				case r.Method == http.MethodPost && r.URL.Path == "/api/albums":
					var body immich.AlbumContent
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Errorf("decode album creation: %v", err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					record(body.AlbumName, body.AssetIDs)
					_, _ = fmt.Fprintf(w, `{"id":"created-album","albumName":%q}`, body.AlbumName)
				case r.Method == http.MethodPut:
					var body immich.UpdateAlbum
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Errorf("decode album update: %v", err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					record(r.PathValue("id"), body.IDS)
					_, _ = w.Write([]byte(`[]`))
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			mux := http.NewServeMux()
			mux.Handle("/api/albums", handler)
			mux.Handle("POST /api/search/metadata", handler)
			mux.Handle("PUT /api/albums/{id}/assets", handler)
			server := httptest.NewServer(mux)
			t.Cleanup(server.Close)
			client, err := immich.NewImmichClient(server.URL, "test-key")
			if err != nil {
				t.Fatal(err)
			}
			uc, _ := newTestUpCmd(t)
			uc.albumsCache.Close()
			t.Cleanup(uc.tagsCache.Close)
			uc.app.Log().Logger = slog.New(slog.DiscardHandler)
			uc.client.Immich = client
			uc.immichAssetsReady = make(chan struct{})
			close(uc.immichAssetsReady)
			ctx := t.Context()
			uc.albumsCache = cache.NewCollectionCache(50, func(album assets.Album, ids []string) (assets.Album, error) {
				return uc.saveAlbum(ctx, album, ids)
			})
			if err := uc.getImmichAlbums(ctx); err != nil {
				uc.albumsCache.Close()
				t.Fatal(err)
			}
			uc.manageAssetAlbums(ctx, fshelper.FSName(nil, "photo.jpg"), tt.assetID, tt.targets)
			uc.albumsCache.Close()
			mu.Lock()
			defer mu.Unlock()
			want := map[string][]string{}
			if tt.want != "" {
				want[tt.want] = []string{tt.assetID}
			}
			if !maps.EqualFunc(writes, want, slices.Equal[[]string]) {
				t.Fatalf("album writes = %v, want %v", writes, want)
			}
		})
	}
}
