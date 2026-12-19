package e2eutils

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// Asset represents a simplified Immich asset returned from search
type Asset struct {
	ID               string   `json:"id"`
	DeviceAssetID    string   `json:"deviceAssetId"`
	DeviceID         string   `json:"deviceId"`
	Type             string   `json:"type"`
	OriginalPath     string   `json:"originalPath"`
	OriginalFileName string   `json:"originalFileName"`
	Resized          bool     `json:"resized"`
	Thumbhash        string   `json:"thumbhash"`
	FileCreatedAt    string   `json:"fileCreatedAt"`
	FileModifiedAt   string   `json:"fileModifiedAt"`
	LocalDateTime    string   `json:"localDateTime"`
	UpdatedAt        string   `json:"updatedAt"`
	IsFavorite       bool     `json:"isFavorite"`
	IsArchived       bool     `json:"isArchived"`
	IsTrashed        bool     `json:"isTrashed"`
	Duration         string   `json:"duration"`
	Checksum         string   `json:"checksum"`
	LivePhotoVideoID string   `json:"livePhotoVideoId"`
	Tags             []string `json:"tags"`
	Rating           int      `json:"rating"`
	Visibility       string   `json:"visibility"`
}

// Stack is a stack of assets as returned by /stacks
type Stack struct {
	ID             string   `json:"id"`
	PrimaryAssetID string   `json:"primaryAssetId"`
	Assets         []*Asset `json:"assets"`
}

// GetAllStacks retrieves all stacks of a user
func GetAllStacks(email, password string) ([]*Stack, error) {
	token, err := UserLogin(email, password)
	if err != nil {
		return nil, fmt.Errorf("failed to login: %w", err)
	}
	resp, err := get(getAPIURL()+"/stacks", token)
	if err != nil {
		return nil, fmt.Errorf("failed to get stacks: %w", err)
	}
	defer resp.Body.Close()
	var stacks []*Stack
	if err := json.NewDecoder(resp.Body).Decode(&stacks); err != nil {
		return nil, fmt.Errorf("failed to decode stacks: %w", err)
	}
	return stacks, nil
}

// SearchMetadataRequest represents the request body for /search/metadata
type SearchMetadataRequest struct {
	Page        int    `json:"page"`
	Size        int    `json:"size"`
	WithExif    bool   `json:"withExif"`
	WithStacked bool   `json:"withStacked"`
	Visibility  string `json:"visibility,omitempty"`
}

// SearchMetadataResponse represents the response from /search/metadata
type SearchMetadataResponse struct {
	Assets struct {
		Count    int      `json:"count"`
		Items    []*Asset `json:"items"`
		NextPage int      `json:"nextPage"`
	} `json:"assets"`
}

// GetAllAssets retrieves all assets for a user using the search/metadata endpoint
// It ignores albums, exifInfo, owner, and people fields
// Returns a map of assets indexed by OriginalFileName. Assets sharing a name overwrite each other;
// use GetAllAssetList when that matters.
func GetAllAssets(email, password string) (map[string]*Asset, error) {
	list, err := GetAllAssetList(email, password)
	if err != nil {
		return nil, err
	}
	assetsByName := make(map[string]*Asset, len(list))
	for _, asset := range list {
		assetsByName[asset.OriginalFileName] = asset
	}
	return assetsByName, nil
}

// GetAllAssetList retrieves all assets for a user using the search/metadata endpoint, in the
// server's order. Locked assets are not returned.
func GetAllAssetList(email, password string) ([]*Asset, error) {
	token, err := UserLogin(email, password)
	if err != nil {
		return nil, fmt.Errorf("failed to login: %w", err)
	}
	return searchAssets(token, "")
}

// GetLockedAssetList retrieves the assets of the user's locked folder.
func GetLockedAssetList(email, password, pinCode string) ([]*Asset, error) {
	token, err := unlockedSession(email, password, pinCode)
	if err != nil {
		return nil, err
	}
	return searchAssets(token, "locked")
}

// GetLockedAssetTags returns the tag values of an asset of the user's locked folder.
func GetLockedAssetTags(email, password, pinCode, assetID string) ([]string, error) {
	token, err := unlockedSession(email, password, pinCode)
	if err != nil {
		return nil, err
	}
	resp, err := get(getAPIURL()+"/assets/"+url.PathEscape(assetID), token)
	if err != nil {
		return nil, fmt.Errorf("failed to get the asset: %w", err)
	}
	defer resp.Body.Close()
	var asset struct {
		Tags []struct {
			Value string `json:"value"`
		} `json:"tags"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&asset); err != nil {
		return nil, fmt.Errorf("failed to decode the asset: %w", err)
	}
	values := make([]string, len(asset.Tags))
	for i, t := range asset.Tags {
		values[i] = t.Value
	}
	return values, nil
}

// unlockedSession logs in and unlocks the session with the PIN code, which is set up first when the
// user has none. Immich returns locked assets only to an unlocked session.
func unlockedSession(email, password, pinCode string) (Token, error) {
	token, err := UserLogin(email, password)
	if err != nil {
		return "", fmt.Errorf("failed to login: %w", err)
	}
	pin := struct {
		PinCode string `json:"pinCode"`
	}{PinCode: pinCode}
	setupErr := closeBody(post(getAPIURL()+"/auth/pin-code", &pin, token))
	if err := closeBody(post(getAPIURL()+"/auth/session/unlock", &pin, token)); err != nil {
		return "", fmt.Errorf("failed to unlock the session: %w (PIN setup: %v)", err, setupErr)
	}
	return token, nil
}

// GetAssetAlbumNames returns the names of the albums holding the asset.
func GetAssetAlbumNames(email, password, assetID string) ([]string, error) {
	token, err := UserLogin(email, password)
	if err != nil {
		return nil, fmt.Errorf("failed to login: %w", err)
	}
	resp, err := get(getAPIURL()+"/albums?assetId="+url.QueryEscape(assetID), token)
	if err != nil {
		return nil, fmt.Errorf("failed to get albums: %w", err)
	}
	defer resp.Body.Close()
	var albums []struct {
		AlbumName string `json:"albumName"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&albums); err != nil {
		return nil, fmt.Errorf("failed to decode albums: %w", err)
	}
	names := make([]string, len(albums))
	for i, a := range albums {
		names[i] = a.AlbumName
	}
	return names, nil
}

func closeBody(resp *http.Response, err error) error {
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// searchAssets pages through search/metadata. An empty visibility uses the server's default.
func searchAssets(token Token, visibility string) ([]*Asset, error) {
	list := []*Asset{}
	request := SearchMetadataRequest{
		Page:        1,
		Size:        1000,
		WithExif:    false, // We don't need exifInfo
		WithStacked: true,
		Visibility:  visibility,
	}

	for {
		resp, err := post(getAPIURL()+"/search/metadata", &request, token)
		if err != nil {
			return nil, fmt.Errorf("failed to search assets (page %d): %w", request.Page, err)
		}

		var searchResp SearchMetadataResponse
		err = json.NewDecoder(resp.Body).Decode(&searchResp)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("failed to decode search response: %w", err)
		}

		list = append(list, searchResp.Assets.Items...)

		if searchResp.Assets.NextPage == 0 {
			break
		}
		request.Page = searchResp.Assets.NextPage
	}

	return list, nil
}
