package archive

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/simulot/immich-go/adapters"
	"github.com/simulot/immich-go/adapters/folder"
	"github.com/simulot/immich-go/internal/assettracker"
	"github.com/simulot/immich-go/internal/fileevent"
	"github.com/simulot/immich-go/internal/fileprocessor"
	"github.com/simulot/immich-go/internal/fshelper/osfs"
	"github.com/spf13/cobra"
)

func (ac *ArchiveCmd) Run(cmd *cobra.Command, adapter adapters.Reader) error {
	// ready to run
	ctx, cancel := context.WithCancel(cmd.Context())
	defer cancel()
	log := ac.app.Log()
	log.Info("in ArchiveCmd.Run", "archivePath", ac.ArchivePath)

	// Initialize the Journal and FileProcessor
	if ac.app.FileProcessor() == nil {
		recorder := fileevent.NewRecorder(ac.app.Log().Logger)
		tracker := assettracker.NewWithLogger(ac.app.Log().Logger, ac.app.DryRun)
		processor := fileprocessor.New(tracker, recorder)
		ac.app.SetFileProcessor(processor)
	}

	p := ac.ArchivePath
	err := os.MkdirAll(p, 0o755)
	if err != nil {
		return err
	}

	destFS := osfs.DirFS(p)
	ac.dest, err = folder.NewLocalAssetWriter(destFS, ".")
	if err != nil {
		return err
	}

	gChan := adapter.Browse(ctx)
	var firstErr error
	errCount := 0
	for {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case g, ok := <-gChan:
			if !ok {
				if err := context.Cause(ctx); err != nil {
					return err
				}
				var writeErr error
				if firstErr != nil {
					writeErr = fmt.Errorf("archive write failures (%d): %w", errCount, firstErr)
				}
				if reader, ok := adapter.(interface{ BrowseError() error }); ok {
					return errors.Join(writeErr, reader.BrowseError())
				}
				return writeErr
			}
			for _, a := range g.Assets {
				err := ac.dest.WriteAsset(ctx, a)
				if err == nil {
					err = a.Close()
				}
				if err != nil {
					ac.app.FileProcessor().RecordAssetError(ctx, a.File, int64(a.FileSize), fileevent.ErrorFileAccess, err)
					errCount++
					if firstErr == nil {
						firstErr = err
					}
					if stopErr := ac.app.ProcessError(err); stopErr != nil {
						return stopErr
					}
				} else {
					// Asset successfully archived
					ac.app.FileProcessor().RecordAssetProcessed(ctx, a.File, int64(a.FileSize), fileevent.ProcessedFileArchived)
				}
			}
		}
	}
}
