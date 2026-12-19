package upload

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/simulot/immich-go/immich"
	"github.com/simulot/immich-go/internal/assets"
)

type countingLockClient struct {
	albumCalls atomic.Int32
}

func (c *countingLockClient) GetAssetAlbums(context.Context, string) ([]immich.AlbumSimplified, error) {
	c.albumCalls.Add(1)
	return nil, nil
}

func (c *countingLockClient) SetAssetsVisibility(context.Context, []string, assets.Visibility) error {
	return nil
}

func TestLockServerAssetDoesNotModifyTheServerAsset(t *testing.T) {
	server := &assets.Asset{ID: "s1", Visibility: assets.VisibilityTimeline}
	got, _ := lockServerAsset(context.Background(), &countingLockClient{}, &lockQueue{}, &assets.Asset{Visibility: assets.VisibilityLocked}, server)
	if got != lockQueued {
		t.Fatalf("got %d, want lockQueued", got)
	}
	if server.Visibility != assets.VisibilityTimeline {
		t.Errorf("the shared server asset was modified: %q", server.Visibility)
	}
}

func TestLockServerAssetOnlyOncePerServerAsset(t *testing.T) {
	c := &countingLockClient{}
	var queue lockQueue
	input := &assets.Asset{Visibility: assets.VisibilityLocked}
	server := &assets.Asset{ID: "s1"}

	if got, _ := lockServerAsset(context.Background(), c, &queue, input, server); got != lockQueued {
		t.Fatalf("first call: got %d, want lockQueued", got)
	}
	if got, _ := lockServerAsset(context.Background(), c, &queue, input, server); got != lockNotNeeded {
		t.Fatalf("second call: got %d, want lockNotNeeded", got)
	}
	if c.albumCalls.Load() != 1 {
		t.Errorf("album checks: got %d, want 1", c.albumCalls.Load())
	}
}

// Run with -race: workers share the server asset of the index.
func TestLockServerAssetConcurrent(t *testing.T) {
	c := &countingLockClient{}
	var queue lockQueue
	server := &assets.Asset{ID: "s1"}

	var wg sync.WaitGroup
	var queued atomic.Int32
	for range 16 {
		wg.Go(func() {
			if got, _ := lockServerAsset(context.Background(), c, &queue, &assets.Asset{Visibility: assets.VisibilityLocked}, server); got == lockQueued {
				queued.Add(1)
			}
		})
	}
	wg.Wait()

	if queued.Load() != 1 || len(queue.take()) != 1 {
		t.Errorf("the asset must be queued once, got %d", queued.Load())
	}
}
