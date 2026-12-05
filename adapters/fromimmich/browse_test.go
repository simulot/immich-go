package fromimmich

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/simulot/immich-go/app"
	"github.com/simulot/immich-go/immich"
)

func TestBrowseReportsSourceSearchFailure(t *testing.T) {
	const message = "test source search rejected"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/search/metadata" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "{\"statusCode\":400,\"message\":\""+message+"\"}")
	}))
	defer server.Close()

	client, err := immich.NewImmichClient(server.URL, "test-key")
	if err != nil {
		t.Fatal(err)
	}
	application := app.New(t.Context(), nil)
	application.SetLog(&app.Log{Logger: slog.New(slog.DiscardHandler)})
	if err := application.OnErrors.Set("continue"); err != nil {
		t.Fatal(err)
	}
	cmd := &FromImmichCmd{
		OnlyArchived: true,
		app:          application,
		client:       app.Client{Immich: client},
	}
	for range cmd.Browse(t.Context()) {
		t.Error("failed source search returned an asset group")
	}
	if err := cmd.BrowseError(); err == nil || !strings.Contains(err.Error(), message) {
		t.Errorf("browse error = %v, want the search failure", err)
	}
}
