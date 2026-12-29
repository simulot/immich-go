package immich

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/simulot/immich-go/internal/assets"
)

func newTestClient(t *testing.T, server *httptest.Server, version string) *ImmichClient {
	t.Helper()
	ic, err := NewImmichClient(server.URL, "test-key")
	if err != nil {
		t.Fatal(err)
	}
	if version != "" {
		ic.SetServerVersion(semver.MustParse(version))
	}
	return ic
}

func TestUpdateAssetUsesVersionedHTTPMethod(t *testing.T) {
	for _, tc := range []struct {
		version string
		method  string
	}{
		{version: "2.6.0", method: http.MethodPut},
		{version: "3.4.3", method: http.MethodPut},
		{version: "4.0.1", method: http.MethodPatch},
	} {
		t.Run(tc.version, func(t *testing.T) {
			var method, contentType string
			var body []byte
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				method = r.Method
				contentType = r.Header.Get("Content-Type")
				body, _ = io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"asset-id"}`))
			}))
			defer server.Close()

			ic := newTestClient(t, server, tc.version)
			if _, err := ic.UpdateAsset(context.Background(), "asset-id", UpdAssetField{Description: "updated"}); err != nil {
				t.Fatal(err)
			}
			if method != tc.method {
				t.Fatalf("method = %s, want %s", method, tc.method)
			}
			if contentType != "application/json" {
				t.Fatalf("content type = %q, want application/json", contentType)
			}
			var payload map[string]any
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatal(err)
			}
			if payload["description"] != "updated" {
				t.Fatalf("unexpected payload: %s", body)
			}
		})
	}
}

func TestUpdateAssetsUsesV4Visibility(t *testing.T) {
	var method string
	var payload map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()

	ic := newTestClient(t, server, "4.0.1")
	if err := ic.UpdateAssets(context.Background(), []string{"a"}, true, true, 1, 2, false, ""); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPatch {
		t.Fatalf("method = %s, want PATCH", method)
	}
	if payload["visibility"] != "archive" {
		t.Fatalf("visibility = %v, want archive", payload["visibility"])
	}
	if _, exists := payload["isArchived"]; exists {
		t.Fatalf("v4 payload must not contain isArchived: %v", payload)
	}

	if err := ic.UpdateAssets(context.Background(), []string{"a"}, false, false, 0, 0, true, ""); err == nil {
		t.Fatal("expected stack changes to be rejected on v4")
	}
}

func TestSearchMetadataUsesCursorPagination(t *testing.T) {
	type requestPayload struct {
		Page   *int   `json:"page"`
		Cursor string `json:"cursor"`
		Size   int    `json:"size"`
	}
	var requests []requestPayload
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload requestPayload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
		}
		requests = append(requests, payload)
		w.Header().Set("Content-Type", "application/json")
		if len(requests) == 1 {
			_, _ = w.Write([]byte(`{"assets":{"items":[{"id":"a"}],"nextCursor":"cursor-1"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"assets":{"items":[{"id":"b"}],"nextCursor":null}}`))
	}))
	defer server.Close()

	ic := newTestClient(t, server, "4.0.1")
	var ids []string
	err := ic.callSearchMetadata(context.Background(), &SearchMetadataQuery{}, func(asset *Asset) error {
		ids = append(ids, asset.ID)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(ids, ",") != "a,b" {
		t.Fatalf("ids = %v, want [a b]", ids)
	}
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(requests))
	}
	if requests[0].Page != nil || requests[0].Cursor != "" {
		t.Fatalf("first request must not include page or cursor: %+v", requests[0])
	}
	if requests[0].Size != 1000 {
		t.Fatalf("first request size = %d, want 1000", requests[0].Size)
	}
	if requests[1].Page != nil || requests[1].Cursor != "cursor-1" {
		t.Fatalf("second request must use only the cursor: %+v", requests[1])
	}
}

func TestSearchMetadataRejectsRepeatedCursor(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"assets":{"items":[],"nextCursor":"same"}}`))
	}))
	defer server.Close()

	ic := newTestClient(t, server, "3.4.3")
	err := ic.callSearchMetadata(context.Background(), &SearchMetadataQuery{}, func(*Asset) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "repeated cursor") {
		t.Fatalf("error = %v, want repeated cursor error", err)
	}
}

func TestSearchMetadataKeepsLegacyPaginationForOldServers(t *testing.T) {
	var pages []int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Page int `json:"page"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
		}
		pages = append(pages, payload.Page)
		w.Header().Set("Content-Type", "application/json")
		if len(pages) == 1 {
			_, _ = w.Write([]byte(`{"assets":{"items":[{"id":"a"}],"nextPage":"2"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"assets":{"items":[{"id":"b"}],"nextPage":null}}`))
	}))
	defer server.Close()

	ic := newTestClient(t, server, "2.6.0")
	var ids []string
	err := ic.callSearchMetadata(context.Background(), &SearchMetadataQuery{}, func(asset *Asset) error {
		ids = append(ids, asset.ID)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(ids, ",") != "a,b" {
		t.Fatalf("ids = %v, want [a b]", ids)
	}
	if len(pages) != 2 || pages[0] != 1 || pages[1] != 2 {
		t.Fatalf("pages = %v, want [1 2]", pages)
	}
}

func TestLegacyAssetResponseFieldsArePreserved(t *testing.T) {
	payload := []byte(`{
		"id": "asset-id",
		"deviceAssetId": "photo.jpg-123",
		"deviceId": "legacy-device",
		"resized": true
	}`)

	var asset Asset
	if err := json.Unmarshal(payload, &asset); err != nil {
		t.Fatal(err)
	}
	if asset.DeviceAssetID != "photo.jpg-123" {
		t.Errorf("deviceAssetId = %q, want photo.jpg-123", asset.DeviceAssetID)
	}
	if asset.DeviceID != "legacy-device" {
		t.Errorf("deviceId = %q, want legacy-device", asset.DeviceID)
	}
	if !asset.Resized {
		t.Error("resized = false, want true")
	}
}

func TestPrepareCallValuesByServerVersion(t *testing.T) {
	file := filepath.Join(t.TempDir(), "photo.jpg")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}

	legacyFields := []string{"deviceAssetId", "deviceId", "assetType", "fileExtension", "isReadOnly"}
	for _, tc := range []struct {
		version    string
		wantLegacy bool
	}{
		{version: "2.6.0", wantLegacy: true},
		{version: "3.4.3", wantLegacy: false},
		{version: "4.0.1", wantLegacy: false},
	} {
		t.Run(tc.version, func(t *testing.T) {
			ic := &ImmichClient{DeviceUUID: "device"}
			ic.SetServerVersion(semver.MustParse(tc.version))
			values := ic.prepareCallValues(&assets.Asset{
				OriginalFileName: "photo.jpg",
				Favorite:         true,
			}, info, ".jpg", "image")
			for _, field := range legacyFields {
				_, present := values[field]
				if present != tc.wantLegacy {
					t.Errorf("field %q present = %v, want %v", field, present, tc.wantLegacy)
				}
			}
			for _, field := range []string{"fileCreatedAt", "fileModifiedAt", "isFavorite", "duration", "visibility"} {
				if _, present := values[field]; !present {
					t.Errorf("expected field %q", field)
				}
			}
		})
	}
}

func TestValidationErrorFormattingDoesNotDependOnVersion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Correlation-ID", "corr-1")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"message":"Validation failed","errors":[{"code":"too_big","path":["description"],"message":"Too big: expected at most 10 characters"}]}`))
	}))
	defer server.Close()

	for _, version := range []string{"", "4.0.1", "5.0.0"} {
		t.Run("version-"+version, func(t *testing.T) {
			ic := newTestClient(t, server, version)
			err := ic.newServerCall(context.Background(), "UpdateAsset").
				do(patchRequest("/assets/id", setJSONBody(map[string]string{"description": "too long"})), responseJSON(&Asset{}))
			if err == nil {
				t.Fatal("expected validation error")
			}
			text := err.Error()
			for _, expected := range []string{"Validation failed", "description: Too big", "correlationId: corr-1"} {
				if !strings.Contains(text, expected) {
					t.Errorf("error %q does not contain %q", text, expected)
				}
			}
			if strings.Contains(text, `"code"`) {
				t.Errorf("error should be formatted instead of dumping JSON: %q", text)
			}
		})
	}
}
