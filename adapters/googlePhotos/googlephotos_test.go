package gp

import (
	"errors"
	"io/fs"
	"testing"
)

// mockFS implements a simple fs.FS for testing
type mockFS struct {
	err error
}

func (m mockFS) Open(name string) (fs.File, error) {
	if m.err != nil {
		return nil, m.err
	}
	return nil, fs.ErrNotExist
}

func (m mockFS) Name() string {
	return "test.zip"
}

func Test_TakeoutCmd_passOneFsWalk(t *testing.T) {
	t.Parallel()

	t.Run("pass: fs.ErrNotExist should not error", func(t *testing.T) {
		t.Parallel()

		toc := &TakeoutCmd{}

		err := toc.passOneFsWalk(t.Context(), mockFS{})
		if err != nil {
			t.Fatalf("expected no error, got %v", err)
		}
	})
}

func TestBrowseReportsSourceWalkFailure(t *testing.T) {
	cause := errors.New("test walk failed")
	cmd := &TakeoutCmd{fsyss: []fs.FS{mockFS{err: cause}}}
	for range cmd.Browse(t.Context()) {
		t.Error("failed source walk returned an asset group")
	}
	if err := cmd.BrowseError(); !errors.Is(err, cause) {
		t.Errorf("browse error = %v, want %v", err, cause)
	}
}
