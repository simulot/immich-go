package folder

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sync"

	"github.com/simulot/immich-go/internal/assets"
	"github.com/simulot/immich-go/internal/exif/sidecars/jsonsidecar"
	"github.com/simulot/immich-go/internal/fshelper"
	"github.com/simulot/immich-go/internal/fshelper/debugfiles"
)

type LocalAssetWriter struct {
	WriteToFS  fs.FS
	dirMu      sync.Mutex
	createdDir map[string]struct{}
}

func NewLocalAssetWriter(fsys fs.FS) (*LocalAssetWriter, error) {
	if _, ok := fsys.(fshelper.FSCanWrite); !ok {
		return nil, errors.New("FS does not support writing")
	}
	return &LocalAssetWriter{
		WriteToFS:  fsys,
		createdDir: make(map[string]struct{}),
	}, nil
}

func (w *LocalAssetWriter) ensureDir(dir string) error {
	w.dirMu.Lock()
	defer w.dirMu.Unlock()

	if _, ok := w.createdDir[dir]; ok {
		return nil
	}
	if err := fshelper.MkdirAll(w.WriteToFS, dir, 0o755); err != nil {
		return err
	}
	w.createdDir[dir] = struct{}{}
	return nil
}

func (w *LocalAssetWriter) WriteAsset(ctx context.Context, a *assets.Asset) error {
	base := a.Base
	dir := w.pathOfAsset(a)
	if err := w.ensureDir(dir); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		r, err := a.OpenFile()
		if err != nil {
			return err
		}
		defer r.Close()

		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			// Add an index to the file name if it already exists, or the XMP or JSON
			index := 0
			ext := path.Ext(base)
			radical := base[:len(base)-len(ext)]
			for {
				if index > 0 {
					base = fmt.Sprintf("%s~%d%s", radical, index, path.Ext(base))
				}
				_, err := fs.Stat(w.WriteToFS, path.Join(dir, base))
				if err == nil {
					index++
					continue
				}
				_, err = fs.Stat(w.WriteToFS, path.Join(dir, base+".XMP"))
				if err == nil {
					index++
					continue
				}
				_, err = fs.Stat(w.WriteToFS, path.Join(dir, base+".JSON"))
				if err == nil {
					index++
					continue
				}
				break
			}

			// write the asset
			err = fshelper.WriteFile(w.WriteToFS, path.Join(dir, base), r)
			if err != nil {
				return err
			}
			// XMP?
			if a.FromSideCar != nil {
				// Sidecar file is set, copy it
				var scr fs.File
				scr, err = a.FromSideCar.File.Open()
				if err != nil {
					return err
				}
				debugfiles.TrackOpenFile(scr, a.FromSideCar.File.Name())
				defer scr.Close()
				defer debugfiles.TrackCloseFile(scr)
				var scw fshelper.WFile
				scw, err = fshelper.OpenFile(w.WriteToFS, path.Join(dir, base+".XMP"), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
				if err != nil {
					return err
				}
				_, err = io.Copy(scw, scr)
				scw.Close()
			}

			// Having metadata from an Application or immich-go JSON?
			if a.FromApplication != nil {
				var scw fshelper.WFile
				scw, err = fshelper.OpenFile(w.WriteToFS, path.Join(dir, base+".JSON"), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
				if err != nil {
					return err
				}
				err = jsonsidecar.Write(a.FromApplication, scw)
				scw.Close()
			}

			return err
		}
	}
}

func (w *LocalAssetWriter) pathOfAsset(a *assets.Asset) string {
	d := a.CaptureDate
	if d.IsZero() {
		return "no-date"
	}
	p := path.Join(fmt.Sprintf("%04d", d.Year()), fmt.Sprintf("%04d-%02d", d.Year(), d.Month()))
	return p
}
