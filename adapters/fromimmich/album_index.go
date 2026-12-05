package fromimmich

import (
	"context"
	"fmt"

	"github.com/simulot/immich-go/immich"
	"github.com/simulot/immich-go/internal/assets"
)

type albumAssetSearch interface {
	GetAlbumAssets(context.Context, string, func(*immich.Asset) error) error
}

func (fic *FromImmichCmd) canIndexAlbums() bool {
	version := fic.client.Immich.Version()
	flags := fic.InclusionFlags
	return version != nil && version.Major() == 3 &&
		!fic.OnlyArchived && !fic.OnlyTrashed && !fic.OnlyFavorite &&
		len(fic.albumIDs) == 0 && len(fic.tagIDs) == 0 && len(fic.peopleIDs) == 0 &&
		fic.MinimalRating <= 1 && fic.Make == "" && fic.Model == "" &&
		fic.Country == "" && fic.State == "" && fic.City == "" &&
		!flags.DateRange.IsSet() && len(flags.ExcludedExtensions) == 0 &&
		len(flags.IncludedExtensions) == 0 && flags.IncludedType == ""
}

func (fic *FromImmichCmd) indexAlbums(ctx context.Context, search albumAssetSearch) (map[string][]immich.AlbumSimplified, error) {
	// On v3 the unfiltered endpoint lists both owned and shared albums in the
	// same order as the asset-specific endpoint. Older versions list owned albums.
	albums, err := fic.client.Immich.GetAllAlbums(ctx)
	if err != nil {
		return nil, err
	}
	if albums == nil {
		return nil, fmt.Errorf("album list missing")
	}

	index := make(map[string][]immich.AlbumSimplified)
	albumIDs := make(map[string]struct{}, len(albums))
	for _, album := range albums {
		if album.ID == "" || album.AssetCount == nil || *album.AssetCount < 0 {
			return nil, fmt.Errorf("album list missing an ID or asset count")
		}
		if _, duplicate := albumIDs[album.ID]; duplicate {
			return nil, fmt.Errorf("album list repeated album ID %q", album.ID)
		}
		albumIDs[album.ID] = struct{}{}
		if *album.AssetCount == 0 {
			continue
		}
		seen := make(map[string]struct{})
		err := search.GetAlbumAssets(ctx, album.ID, func(a *immich.Asset) error {
			if a == nil || a.ID == "" || a.Visibility == "" {
				return fmt.Errorf("album %q returned an incomplete asset", album.ID)
			}
			if !albumIndexCovers(a) {
				return nil
			}
			if _, duplicate := seen[a.ID]; duplicate {
				return fmt.Errorf("album %q repeated asset ID %q", album.ID, a.ID)
			}
			seen[a.ID] = struct{}{}
			index[a.ID] = append(index[a.ID], album)
			return nil
		})
		if err != nil {
			return nil, err
		}
		if len(seen) != *album.AssetCount {
			return nil, fmt.Errorf("album %q returned %d active timeline or archived assets, expected %d", album.ID, len(seen), *album.AssetCount)
		}
	}
	return index, nil
}

// These are the assets covered by the server's reported album count.
func albumIndexCovers(a *immich.Asset) bool {
	return !a.IsTrashed &&
		(a.Visibility == string(assets.VisibilityTimeline) || a.Visibility == string(assets.VisibilityArchive))
}
