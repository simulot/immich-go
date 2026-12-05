package adapters

import (
	"context"
	"sync"

	"github.com/simulot/immich-go/internal/assets"
	"github.com/spf13/cobra"
)

type Reader interface {
	Browse(cxt context.Context) chan *assets.Group
}

// BrowseResult keeps the first source error so consumers can check it after
// the asset stream closes.
type BrowseResult struct {
	mu  sync.Mutex
	err error
}

func (r *BrowseResult) RecordBrowseError(err error) {
	if err == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err == nil {
		r.err = err
	}
}

func (r *BrowseResult) BrowseError() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

type AssetWriter interface {
	WriteAsset(context.Context, *assets.Asset) error
	// WriteGroup(ctx context.Context, group *assets.Group) error
}

type Runner interface {
	Run(cmd *cobra.Command, adapter Reader) error
}
