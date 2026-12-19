package upload

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/simulot/immich-go/app"
	"github.com/simulot/immich-go/immich"
	"github.com/simulot/immich-go/internal/assets"
	"github.com/simulot/immich-go/internal/assets/cache"
	"github.com/simulot/immich-go/internal/assettracker"
	"github.com/simulot/immich-go/internal/fileevent"
	"github.com/simulot/immich-go/internal/fileprocessor"
	"github.com/simulot/immich-go/internal/fshelper"
	"github.com/spf13/cobra"
)

type fakeLockClient struct {
	immich.ImmichInterface
	albums    []immich.AlbumSimplified
	albumsErr error
	updateErr error

	albumCalls int
	batches    [][]string
	events     *[]string // shared journal of the server calls, when set
}

func (f *fakeLockClient) GetAssetAlbums(_ context.Context, _ string) ([]immich.AlbumSimplified, error) {
	f.albumCalls++
	return f.albums, f.albumsErr
}

func (f *fakeLockClient) SetAssetsVisibility(ctx context.Context, ids []string, v assets.Visibility) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if v != assets.VisibilityLocked {
		return fmt.Errorf("unexpected visibility %q", v)
	}
	f.batches = append(f.batches, slices.Clone(ids))
	if f.events != nil {
		*f.events = append(*f.events, "lock")
	}
	return f.updateErr
}

func TestLockServerAsset(t *testing.T) {
	locked := &assets.Asset{Visibility: assets.VisibilityLocked}
	regular := &assets.Asset{}

	tcs := []struct {
		name        string
		input       *assets.Asset
		server      *assets.Asset
		client      *fakeLockClient
		want        lockOutcome
		wantAlbumQs int
	}{
		{
			name:   "input not locked",
			input:  regular,
			server: &assets.Asset{ID: "s1"},
			client: &fakeLockClient{},
			want:   lockNotNeeded,
		},
		{
			name:   "server asset already locked",
			input:  locked,
			server: &assets.Asset{ID: "s1", Visibility: assets.VisibilityLocked},
			client: &fakeLockClient{},
			want:   lockNotNeeded,
		},
		{
			name:   "no server asset",
			input:  locked,
			server: nil,
			client: &fakeLockClient{},
			want:   lockNotNeeded,
		},
		{
			name:        "locked and no albums",
			input:       locked,
			server:      &assets.Asset{ID: "s1", Visibility: assets.VisibilityTimeline},
			client:      &fakeLockClient{},
			want:        lockQueued,
			wantAlbumQs: 1,
		},
		{
			name:        "hidden by an interrupted run",
			input:       locked,
			server:      &assets.Asset{ID: "s1", Visibility: assets.VisibilityHidden},
			client:      &fakeLockClient{},
			want:        lockQueued,
			wantAlbumQs: 1,
		},
		{
			name:   "server asset in album is left untouched, even if the cache knows no album",
			input:  locked,
			server: &assets.Asset{ID: "s1"},
			client: &fakeLockClient{
				albums: []immich.AlbumSimplified{{ID: "a1", AlbumName: "Holidays"}},
			},
			want:        lockSkipped,
			wantAlbumQs: 1,
		},
		{
			name:        "albums can't be checked",
			input:       locked,
			server:      &assets.Asset{ID: "s1"},
			client:      &fakeLockClient{albumsErr: errors.New("boom")},
			want:        lockSkipped,
			wantAlbumQs: 1,
		},
	}

	for _, tc := range tcs {
		t.Run(tc.name, func(t *testing.T) {
			var queue lockQueue
			got, reason := lockServerAsset(context.Background(), tc.client, &queue, tc.input, tc.server)
			if got != tc.want {
				t.Fatalf("outcome: got %d, want %d (%s)", got, tc.want, reason)
			}
			if got == lockSkipped && reason == "" {
				t.Error("a skipped lock must explain why")
			}
			if tc.client.albumCalls != tc.wantAlbumQs {
				t.Errorf("album checks: got %d, want %d", tc.client.albumCalls, tc.wantAlbumQs)
			}
			if len(tc.client.batches) > 0 {
				t.Error("the server asset must not be locked before the end of the run")
			}
			if queued := tc.server != nil && queue.contains(tc.server.ID); queued != (got == lockQueued) {
				t.Errorf("queued: got %v, want %v", queued, got == lockQueued)
			}
		})
	}
}

// newLockUpCmd returns an UpCmd with n assets queued for the locked folder, and the event recorder.
func newLockUpCmd(t *testing.T, client *fakeLockClient, n int) (*UpCmd, *fileevent.Recorder) {
	t.Helper()
	a := app.New(context.Background(), &cobra.Command{})
	a.Log().SetLogWriter(io.Discard)
	recorder := fileevent.NewRecorder(slog.New(slog.NewTextHandler(io.Discard, nil)))
	a.SetFileProcessor(fileprocessor.New(assettracker.New(), recorder))
	uc := &UpCmd{app: a, client: app.Client{Immich: client}}
	fsys := fstest.MapFS{}
	for i := range n {
		uc.toLock.add(fmt.Sprintf("id-%04d", i), fshelper.FSName(fsys, fmt.Sprintf("photo-%04d.jpg", i)))
	}
	return uc, recorder
}

func TestLockQueuedAssets(t *testing.T) {
	const n = lockBatchSize + 1
	tcs := []struct {
		name        string
		updateErr   error
		cancel      bool
		wantLocked  int64
		wantSkipped int64
	}{
		{name: "locked by batches", wantLocked: n},
		{name: "locked even when the run is cancelled", cancel: true, wantLocked: n},
		{name: "failures are reported, not returned", updateErr: errors.New("boom"), wantSkipped: n},
	}
	for _, tc := range tcs {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeLockClient{updateErr: tc.updateErr}
			uc, recorder := newLockUpCmd(t, client, n)
			ctx, cancel := context.WithCancel(context.Background())
			if tc.cancel {
				cancel()
			}
			defer cancel()

			uc.lockQueuedAssets(ctx)

			if len(client.batches) != 2 || len(client.batches[0]) != lockBatchSize || len(client.batches[1]) != 1 {
				t.Errorf("batches: got %d (%d, ...), want 2 (%d, 1)", len(client.batches), len(client.batches[0]), lockBatchSize)
			}
			counts := recorder.GetCounts()
			if counts[fileevent.ProcessedLocked] != tc.wantLocked || counts[fileevent.ProcessedLockSkipped] != tc.wantSkipped {
				t.Errorf("events: locked=%d skipped=%d, want %d and %d",
					counts[fileevent.ProcessedLocked], counts[fileevent.ProcessedLockSkipped], tc.wantLocked, tc.wantSkipped)
			}

			uc.lockQueuedAssets(ctx)
			if len(client.batches) != 2 {
				t.Error("the queue must be emptied")
			}
		})
	}
}

// Once locked, an asset can't be tagged or added to an album with an API key.
func TestFinishingLocksAfterAlbumsAndTags(t *testing.T) {
	var journal []string
	client := &fakeLockClient{events: &journal}
	uc, _ := newLockUpCmd(t, client, 1)
	uc.albumsCache = cache.NewCollectionCache(50, func(album assets.Album, ids []string) (assets.Album, error) {
		journal = append(journal, "album")
		return album, nil
	})
	uc.tagsCache = cache.NewCollectionCache(50, func(tag assets.Tag, ids []string) (assets.Tag, error) {
		journal = append(journal, "tag")
		return tag, nil
	})
	uc.albumsCache.AddIDToCollection("album", assets.NewAlbum("", "album", ""), "id-0000")
	uc.tagsCache.AddIDToCollection("tag", assets.Tag{Name: "tag"}, "id-0000")

	if err := uc.finishing(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(journal, []string{"album", "tag", "lock"}) {
		t.Errorf("server calls: got %v, want [album tag lock]", journal)
	}
}
