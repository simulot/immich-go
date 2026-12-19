//go:build e2e

package client

import (
	"slices"
	"sort"
	"testing"

	"github.com/simulot/immich-go/app/root"
	e2eutils "github.com/simulot/immich-go/internal/e2e/e2eUtils"
	"github.com/simulot/immich-go/internal/fileevent"
)

const (
	lockedData    = "DATA/fromGooglePhotos/locked"
	lockedPinCode = "123456"
)

// The server holds moved.jpg and in-album.jpg (in the Trip album), imported before they were locked
// (DATA/fromGooglePhotos/locked/before). The takeout (.../takeout) has regular.jpg, and locked.jpg,
// moved.jpg and in-album.jpg flagged inLockedFolder.
//
// locked.jpg is uploaded to the locked folder, regular.jpg to the timeline. moved.jpg is moved to
// the locked folder. in-album.jpg stays on the timeline: locking it would remove it from Trip.
// Both locked photos keep the takeout tag: they are locked at the end of the run, once tagged.
// A second import changes nothing.
func Test_FromGooglePhotos_Locked(t *testing.T) {
	adm, err := getUser("admin@immich.app")
	if err != nil {
		t.Fatalf("can't get admin user: %v", err)
	}
	u1, err := createUser("minimal")
	if err != nil {
		t.Fatalf("can't create user: %v", err)
	}

	runLockedTakeout(t, lockedData+"/before", u1, adm, map[fileevent.Code]int64{
		fileevent.ProcessedUploadSuccess: 2,
		fileevent.ProcessedAlbumAdded:    1,
	})
	before := checkAssets(t, "timeline", serverAssets(t, u1), "timeline", "in-album.jpg", "moved.jpg")
	movedID := before["moved.jpg"].ID

	check := func() {
		t.Helper()
		timeline := checkAssets(t, "timeline", serverAssets(t, u1), "timeline", "in-album.jpg", "regular.jpg")
		locked := checkAssets(t, "locked folder", lockedAssets(t, u1), "locked", "locked.jpg", "moved.jpg")
		if a := locked["moved.jpg"]; a != nil && a.ID != movedID {
			t.Errorf("moved.jpg has ID %s, want %s: it must be moved, not uploaded again", a.ID, movedID)
		}
		for name, a := range locked {
			tags, err := e2eutils.GetLockedAssetTags(u1.Email, u1.Password, lockedPinCode, a.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(tags, "takeout") { // the takeout tag is named after the takeout folder
				t.Errorf("%s has tags %v, want the takeout tag", name, tags)
			}
		}
		if a := timeline["in-album.jpg"]; a != nil {
			albums, err := e2eutils.GetAssetAlbumNames(u1.Email, u1.Password, a.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(albums, []string{"Trip"}) {
				t.Errorf("in-album.jpg is in albums %v, want [Trip]", albums)
			}
		}
	}

	runLockedTakeout(t, lockedData+"/takeout", u1, adm, map[fileevent.Code]int64{
		fileevent.ProcessedUploadSuccess:   2, // regular.jpg, locked.jpg
		fileevent.DiscardedServerDuplicate: 2, // moved.jpg, in-album.jpg
		fileevent.ProcessedLockSkipped:     1, // in-album.jpg
		fileevent.ProcessedLocked:          2, // locked.jpg, moved.jpg
	})
	check()

	runLockedTakeout(t, lockedData+"/takeout", u1, adm, map[fileevent.Code]int64{
		fileevent.ProcessedUploadSuccess: 0,
		fileevent.ProcessedLockSkipped:   1, // in-album.jpg
		fileevent.ProcessedLocked:        0,
	})
	check()
}

// With --include-locked=false, the locked photos are not imported, and the server assets are left untouched.
func Test_FromGooglePhotos_LockedExcluded(t *testing.T) {
	adm, err := getUser("admin@immich.app")
	if err != nil {
		t.Fatalf("can't get admin user: %v", err)
	}
	u1, err := createUser("minimal")
	if err != nil {
		t.Fatalf("can't create user: %v", err)
	}

	runLockedTakeout(t, lockedData+"/takeout", u1, adm, map[fileevent.Code]int64{
		fileevent.ProcessedUploadSuccess: 1, // regular.jpg
		fileevent.DiscardedFiltered:      3, // locked.jpg, moved.jpg, in-album.jpg
	}, "--include-locked=false")

	checkAssets(t, "timeline", serverAssets(t, u1), "timeline", "regular.jpg")
	checkAssets(t, "locked folder", lockedAssets(t, u1), "locked")
}

func runLockedTakeout(t *testing.T, dir string, u1, adm user, want map[fileevent.Code]int64, flags ...string) {
	t.Helper()
	ctx := t.Context()
	c, a := root.RootImmichGoCommand(ctx)
	args := make([]string, 0, 9+len(flags))
	args = append(args,
		"upload", "from-google-photos",
		"--server="+ImmichURL,
		"--api-key="+u1.APIKey,
		"--admin-api-key="+adm.APIKey,
		"--no-ui",
		"--api-trace",
		"--log-level=debug",
	)
	args = append(args, flags...)
	c.SetArgs(append(args, dir))
	err := c.ExecuteContext(ctx)
	if err != nil && a.Log().GetSLog() != nil {
		a.Log().Error(err.Error())
	}
	if err != nil {
		t.Fatalf("%s: unexpected error: %v", dir, err)
	}
	e2eutils.CheckResults(t, want, false, a.FileProcessor())
}

func serverAssets(t *testing.T, u user) []*e2eutils.Asset {
	t.Helper()
	list, err := e2eutils.GetAllAssetList(u.Email, u.Password)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func lockedAssets(t *testing.T, u user) []*e2eutils.Asset {
	t.Helper()
	list, err := e2eutils.GetLockedAssetList(u.Email, u.Password, lockedPinCode)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// checkAssets asserts the assets are exactly the given names, all with the given visibility, and
// returns them by name. A duplicate shows up as a repeated name.
func checkAssets(t *testing.T, where string, list []*e2eutils.Asset, visibility string, names ...string) map[string]*e2eutils.Asset {
	t.Helper()
	byName := make(map[string]*e2eutils.Asset, len(list))
	gotNames := make([]string, 0, len(list))
	for _, a := range list {
		byName[a.OriginalFileName] = a
		gotNames = append(gotNames, a.OriginalFileName)
		if a.Visibility != visibility {
			t.Errorf("%s: %s has visibility %q, want %q", where, a.OriginalFileName, a.Visibility, visibility)
		}
	}
	sort.Strings(gotNames)
	if !slices.Equal(gotNames, names) {
		t.Errorf("%s: got assets %v, want %v", where, gotNames, names)
	}
	return byName
}
