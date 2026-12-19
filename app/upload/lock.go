package upload

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/simulot/immich-go/immich"
	"github.com/simulot/immich-go/internal/assets"
	"github.com/simulot/immich-go/internal/fileevent"
	"github.com/simulot/immich-go/internal/fshelper"
)

// Immich denies API keys any access to a locked asset: once locked, it can't be updated, tagged,
// stacked or copied. So assets are moved to the locked folder in one batch at the end of the run,
// after their metadata, tags, stacks and albums are set. New locked assets are uploaded hidden
// meanwhile. If the run stops before, they stay hidden, and the next run locks them.

type lockOutcome int

const (
	lockNotNeeded lockOutcome = iota // nothing to do: input not locked, server asset already locked or queued
	lockQueued                       // server asset queued for the locked folder
	lockSkipped                      // server asset left untouched, see the returned reason
)

// lockBatchSize is the number of assets locked per server call.
const lockBatchSize = 500

// lockClient is the part of the Immich client needed to lock assets.
type lockClient interface {
	GetAssetAlbums(ctx context.Context, assetID string) ([]immich.AlbumSimplified, error)
	SetAssetsVisibility(ctx context.Context, ids []string, visibility assets.Visibility) error
}

type lockEntry struct {
	id   string
	file fshelper.FSAndName
}

// lockQueue holds the server assets to move to the locked folder at the end of the run.
// The zero value is ready to use.
type lockQueue struct {
	mu      sync.Mutex
	entries map[string]lockEntry // by server asset ID
}

// add queues the server asset. It returns false when the asset is already queued.
func (q *lockQueue) add(id string, file fshelper.FSAndName) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, ok := q.entries[id]; ok {
		return false
	}
	if q.entries == nil {
		q.entries = map[string]lockEntry{}
	}
	q.entries[id] = lockEntry{id: id, file: file}
	return true
}

func (q *lockQueue) contains(id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	_, ok := q.entries[id]
	return ok
}

// take empties the queue and returns its entries, sorted by ID.
func (q *lockQueue) take() []lockEntry {
	q.mu.Lock()
	defer q.mu.Unlock()
	entries := make([]lockEntry, 0, len(q.entries))
	for _, e := range q.entries {
		entries = append(entries, e)
	}
	q.entries = nil
	slices.SortFunc(entries, func(a, b lockEntry) int { return cmp.Compare(a.id, b.id) })
	return entries
}

// lockServerAsset queues the server asset for the Immich locked folder when the input asset is locked.
// Immich removes locked assets from albums, so an asset belonging to albums is left untouched.
// Albums are read from the server, the cached ones may be incomplete.
// Server assets are shared between workers and are never modified.
func lockServerAsset(ctx context.Context, c lockClient, queue *lockQueue, input, server *assets.Asset) (lockOutcome, string) {
	if input.Visibility != assets.VisibilityLocked || server == nil || server.ID == "" || server.Visibility == assets.VisibilityLocked || queue.contains(server.ID) {
		return lockNotNeeded, ""
	}

	if reason := lockBlocker(ctx, c, server.ID); reason != "" {
		return lockSkipped, reason
	}

	if !queue.add(server.ID, input.File) {
		return lockNotNeeded, ""
	}
	return lockQueued, ""
}

// lockBlocker returns why the server asset can't be locked, or "" when it can.
func lockBlocker(ctx context.Context, c lockClient, id string) string {
	albums, err := c.GetAssetAlbums(ctx, id)
	if err != nil {
		return fmt.Sprintf("can't check the albums of the server asset: %s", err)
	}
	if len(albums) > 0 {
		names := make([]string, len(albums))
		for i, a := range albums {
			names[i] = a.AlbumName
		}
		return fmt.Sprintf("the asset belongs to albums %q, locking it would remove it from them", names)
	}
	return ""
}

// ensureLocked queues the server asset matching a locked input asset for the locked folder. It never fails the upload.
func (uc *UpCmd) ensureLocked(ctx context.Context, a, serverAsset *assets.Asset) {
	outcome, reason := lockServerAsset(ctx, uc.client.Immich, &uc.toLock, a, serverAsset)
	switch outcome {
	case lockQueued:
		uc.app.Log().Debug("server asset queued for the locked folder", "file", a.File, "ID", serverAsset.ID)
	case lockSkipped:
		uc.app.FileProcessor().Logger().Record(ctx, fileevent.ProcessedLockSkipped, a.File, "reason", reason)
	case lockNotNeeded:
	}
}

// lockQueuedAssets moves the queued assets to the locked folder. It must run once albums and tags are saved.
// It runs even when the upload is cancelled, to not leave the assets hidden. Failures don't fail the run.
func (uc *UpCmd) lockQueuedAssets(ctx context.Context) {
	entries := uc.toLock.take()
	if len(entries) == 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	failed := 0
	for chunk := range slices.Chunk(entries, lockBatchSize) {
		ids := make([]string, len(chunk))
		for i, e := range chunk {
			ids[i] = e.id
		}
		err := uc.client.Immich.SetAssetsVisibility(ctx, ids, assets.VisibilityLocked)
		for _, e := range chunk {
			if err != nil {
				uc.app.FileProcessor().Logger().Record(ctx, fileevent.ProcessedLockSkipped, e.file, "reason", fmt.Sprintf("can't move the asset to the locked folder: %s", err))
				continue
			}
			uc.app.FileProcessor().Logger().Record(ctx, fileevent.ProcessedLocked, e.file)
		}
		if err != nil {
			failed += len(chunk)
		}
	}
	if failed > 0 {
		uc.app.Log().Error(fmt.Sprintf("%d assets were not moved to the locked folder, run the same command again to move them", failed))
	}
}
