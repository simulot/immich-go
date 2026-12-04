package folder

import (
	"encoding/csv"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/simulot/immich-go/internal/assets"
	"github.com/simulot/immich-go/internal/gen"
)

type iCloudMeta struct {
	albums []assets.Album
}

const allICloudInputs = -1

type iCloudPhotoKey struct {
	input int
	name  string
}

type iCloudPhotoDetails struct {
	files   int
	date    time.Time
	hasDate bool
}

// iCloudPhotoIndex is populated during the CSV pass and read after its workers finish.
type iCloudPhotoIndex struct {
	mu      sync.Mutex
	entries map[iCloudPhotoKey]iCloudPhotoDetails
}

func (idx *iCloudPhotoIndex) addFile(input int, name string) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	for _, source := range [2]int{input, allICloudInputs} {
		key := iCloudPhotoKey{source, name}
		details := idx.entries[key]
		details.files++
		idx.entries[key] = details
	}
}

func (idx *iCloudPhotoIndex) addDate(input int, name string, date time.Time) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	for _, source := range [2]int{input, allICloudInputs} {
		key := iCloudPhotoKey{source, name}
		details := idx.entries[key]
		if !details.hasDate {
			details.date = date
		} else if !details.date.Equal(date) {
			details.date = time.Time{} // conflicting rows
		}
		details.hasDate = true
		idx.entries[key] = details
	}
}

// captureDate prefers the asset's input. Metadata from another input can
// apply when there is just one file with that name across the import.
func (idx *iCloudPhotoIndex) captureDate(input int, name string) (date time.Time, ambiguous bool) {
	local := idx.entries[iCloudPhotoKey{input, name}]
	all := idx.entries[iCloudPhotoKey{allICloudInputs, name}]
	switch {
	case !local.hasDate && !all.hasDate:
		return time.Time{}, false
	case local.files != 1:
		return time.Time{}, true
	case local.hasDate:
		return local.date, local.date.IsZero()
	case all.files == 1:
		return all.date, all.date.IsZero()
	default:
		return time.Time{}, true
	}
}

func (idx *iCloudPhotoIndex) hasDate(name string) bool {
	return idx.entries[iCloudPhotoKey{allICloudInputs, name}].hasDate
}

func UseICloudMemory(m *gen.SyncMap[string, iCloudMeta], fsys fs.FS, filename string) (string, error) {
	file, err := fsys.Open(filename)
	if err != nil {
		return "", err
	}
	defer file.Close()
	albumName := "Memory " + strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))

	return albumName, useAlbum(m, file, albumName)
}

func UseICloudAlbum(m *gen.SyncMap[string, iCloudMeta], fsys fs.FS, filename string) (string, error) {
	file, err := fsys.Open(filename)
	if err != nil {
		return "", err
	}
	defer file.Close()
	albumName := strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))

	return albumName, useAlbum(m, file, albumName)
}

func useAlbum(m *gen.SyncMap[string, iCloudMeta], file fs.File, albumName string) error {
	reader := csv.NewReader(file)
	records, err := reader.ReadAll()
	if err != nil {
		return errors.Join(err, errors.New("failed to read all csv records"))
	}
	// icloud takeouts can have empty csv files
	// https://github.com/simulot/immich-go/issues/924
	if len(records) == 0 {
		return nil // nothing to do
	}
	for _, record := range records[1:] {
		if len(record) != 1 {
			return errors.Join(err, errors.New("invalid record"))
		}
		fileName := record[0]
		meta, _ := m.Load(fileName)
		meta.albums = append(meta.albums, assets.Album{Title: albumName})
		m.Store(fileName, meta)
	}

	return nil
}

// Example:
// imgName,fileChecksum,favorite,hidden,deleted,originalCreationDate,viewCount,importDate
// IMG_7938.HEIC,AfQj57ORF2JIumUCjO+PawZ9nqPg,no,no,no,"Saturday June 4,2022 12:11 PM GMT",10,"Saturday June 4,2022 12:11 PM GMT"
func UseICloudPhotoDetails(idx *iCloudPhotoIndex, input int, fsys fs.FS, filename string) error {
	file, err := fsys.Open(filename)
	if err != nil {
		return err
	}
	defer file.Close()

	reader := csv.NewReader(file)
	records, err := reader.ReadAll()
	if err != nil {
		return errors.Join(err, errors.New("failed to read all csv records"))
	}
	// icloud takeouts can have empty csv files
	// https://github.com/simulot/immich-go/issues/924
	if len(records) == 0 {
		return nil // nothing to do
	}

	// skip header
	for _, record := range records[1:] {
		if len(record) != 8 {
			return errors.Join(err, errors.New("invalid record"))
		}
		fileName := record[0]
		originalCreationDate := record[5]
		t, err := time.Parse("Monday January 2,2006 15:04 PM GMT", originalCreationDate)
		if err != nil {
			return errors.Join(err, errors.New("invalid original creation date"))
		}
		idx.addDate(input, fileName, t)
	}

	return nil
}
