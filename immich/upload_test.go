package immich

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"testing"
	"testing/fstest"
	"time"

	"github.com/simulot/immich-go/internal/assets"
	"github.com/stretchr/testify/require"
)

func TestJoinUploadErrors(t *testing.T) {
	otherErr := errors.New("other error")

	tests := []struct {
		name      string
		status    string
		callErr   error
		writerErr error
		wantNil   bool
		wantIs    error
	}{
		{
			name:      "duplicate ignores writer closed pipe",
			status:    UploadDuplicate,
			writerErr: io.ErrClosedPipe,
			wantNil:   true,
		},
		{
			name:    "duplicate ignores wrapped call closed pipe",
			status:  UploadDuplicate,
			callErr: fmt.Errorf("upload request: %w", io.ErrClosedPipe),
			wantNil: true,
		},
		{
			name:      "duplicate preserves unrelated writer error",
			status:    UploadDuplicate,
			writerErr: otherErr,
			wantIs:    otherErr,
		},
		{
			name:      "duplicate drops closed pipe but preserves other error",
			status:    UploadDuplicate,
			callErr:   otherErr,
			writerErr: io.ErrClosedPipe,
			wantIs:    otherErr,
		},
		{
			name:      "created upload preserves closed pipe",
			status:    UploadCreated,
			writerErr: io.ErrClosedPipe,
			wantIs:    io.ErrClosedPipe,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := joinUploadErrors(test.status, test.callErr, test.writerErr)
			if test.wantNil {
				require.NoError(t, err)
				return
			}

			require.ErrorIs(t, err, test.wantIs)
		})
	}
}

func TestPrepareCallValuesCaptureDateUTC(t *testing.T) {
	local := time.FixedZone("UTC+8", 8*60*60)
	asset := &assets.Asset{
		OriginalFileName: "DJI_20261123124101_0002_D.MP4",
		CaptureDate:      time.Date(2026, 11, 23, 12, 41, 2, 125*int(time.Millisecond), local),
	}
	info, err := fs.Stat(fstest.MapFS{asset.OriginalFileName: &fstest.MapFile{}}, asset.OriginalFileName)
	require.NoError(t, err)

	values := (&ImmichClient{}).prepareCallValues(asset, info, ".MP4", "video")

	require.Equal(t, "2026-11-23T04:41:02.125Z", values["fileCreatedAt"])
}
