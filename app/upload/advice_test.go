package upload

import (
	"testing"
	"time"

	"github.com/simulot/immich-go/immich"
	"github.com/simulot/immich-go/internal/assets"
	"github.com/simulot/immich-go/internal/fshelper"
)

// localAsset builds an asset as the Google Photos adapter does for a takeout file: File is the name in
// the archive, OriginalFileName the title of the sidecar (which is the original's name, also for
// the "-edited" variant), and CaptureDate the sidecar's date.
func localAsset(fileName string, size int64, checksum string, date time.Time) *assets.Asset {
	return &assets.Asset{
		File: fshelper.FSName(nil, "Takeout/Google Photos/album/"+fileName),
		// the sidecar's title is the original's name, also for the "-edited" variant
		OriginalFileName: "X.jpg",
		FileSize:         int(size),
		Checksum:         checksum,
		CaptureDate:      date,
	}
}

func TestAssetIndexAllowsDuplicateServerChecksums(t *testing.T) {
	index := newAssetIndex()
	first := &assets.Asset{ID: "first", OriginalFileName: "same.jpg", Checksum: "same-checksum"}
	second := &assets.Asset{ID: "second", OriginalFileName: "same.jpg", Checksum: "same-checksum"}

	index.add(first, false)
	index.add(second, false)

	if index.getByID("first") == nil || index.getByID("second") == nil {
		t.Fatal("both server assets should remain indexed by ID")
	}
	if got, ok := index.byName.Load("same.jpg"); !ok || len(got) != 2 {
		t.Fatalf("expected both server assets in filename index, got %v", got)
	}
	if got, ok := index.byChecksum.Load("same-checksum"); !ok || got != first {
		t.Fatal("checksum lookup should keep the first indexed server asset")
	}
}

func TestShouldUpload_replacementOptions(t *testing.T) {
	date := time.Date(2023, 11, 14, 22, 13, 20, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		localSize int64
		threshold int64
		overwrite bool
		noReplace bool
		want      AdviceCode
	}{
		{name: "no-replace skips larger local file", localSize: 2000, noReplace: true, want: BetterOnServer},
		{name: "no-replace takes precedence over overwrite", localSize: 2000, overwrite: true, noReplace: true, want: BetterOnServer},
		{name: "below threshold keeps server copy", localSize: 1499, threshold: 500, want: BetterOnServer},
		{name: "threshold boundary allows replacement", localSize: 1500, threshold: 500, want: SmallerOnServer},
		{name: "overwrite bypasses threshold", localSize: 1100, threshold: 500, overwrite: true, want: ForceUpload},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := serverAsset("server", 1000, "server-checksum", date)
			local := localAsset("X.jpg", tc.localSize, "local-checksum", date)
			index := newAssetIndex()
			index.add(server, false)

			advice, err := index.ShouldUpload(local, &UpCmd{
				Overwrite:          tc.overwrite,
				OverwriteThreshold: tc.threshold,
				NoReplace:          tc.noReplace,
			})
			if err != nil {
				t.Fatal(err)
			}
			if advice.Advice != tc.want {
				t.Fatalf("got %s (%s), want %s", advice.Advice, advice.Message, tc.want)
			}
		})
	}
}

func TestShouldUpload_editedSiblingIsNotAServerVariant(t *testing.T) {
	date := time.Date(2023, 11, 14, 22, 13, 20, 0, time.UTC)

	for _, tc := range []struct {
		name         string
		originalSize int64
		editedSize   int64
	}{
		{"original bigger than edited", 1141253, 34096},
		{"original smaller than edited", 35565, 1148341},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := localAsset("X.jpg", tc.originalSize, "sha-original", date)
			edited := localAsset("X-edited.jpg", tc.editedSize, "sha-edited", date)
			g := assets.NewGroup(assets.GroupByOther, edited, original)

			ii := newAssetIndex()
			uc := &UpCmd{}

			// the edited file is processed first: not on the server, uploaded and indexed
			advice, err := ii.ShouldUpload(edited, uc, g.Assets...)
			if err != nil {
				t.Fatal(err)
			}
			if advice.Advice != NotOnServer {
				t.Fatalf("edited: got %s, want NotOnServer", advice.Advice)
			}
			edited.ID = "id-edited"
			ii.addLocalAsset(edited)

			// the original must not be taken for a smaller/bigger version of its edited sibling
			advice, err = ii.ShouldUpload(original, uc, g.Assets...)
			if err != nil {
				t.Fatal(err)
			}
			if advice.Advice != NotOnServer {
				t.Errorf("original: got %s (%s), want NotOnServer", advice.Advice, advice.Message)
			}
		})
	}
}

func TestShouldUpload_sameNameOutsideTheGroupIsStillAVariant(t *testing.T) {
	date := time.Date(2023, 11, 14, 22, 13, 20, 0, time.UTC)

	// a copy of X.jpg from another directory of the takeout, uploaded earlier in the run
	other := localAsset("X.jpg", 1000, "sha-other", date)
	other.ID = "id-other"
	ii := newAssetIndex()
	ii.addLocalAsset(other)

	original := localAsset("X.jpg", 2000, "sha-original", date)
	sibling := localAsset("X-edited.jpg", 500, "sha-edited", date)
	g := assets.NewGroup(assets.GroupByOther, sibling, original)

	advice, err := ii.ShouldUpload(original, &UpCmd{}, g.Assets...)
	if err != nil {
		t.Fatal(err)
	}
	if advice.Advice != SmallerOnServer || advice.ServerAsset != other {
		t.Errorf("got %s for %v, want SmallerOnServer for the other directory's copy", advice.Advice, advice.ServerAsset)
	}
}

func TestStackIDs(t *testing.T) {
	a := func(id string) *assets.Asset { return &assets.Asset{ID: id} }
	for _, tc := range []struct {
		name  string
		g     *assets.Group
		cover int
		want  []string
	}{
		{"cover first", assets.NewGroup(assets.GroupByBurst, a("1"), a("2"), a("3")), 1, []string{"2", "1", "3"}},
		{"empty ids are left out", assets.NewGroup(assets.GroupByOther, a(""), a("2"), a("")), 0, []string{"2"}},
		{"duplicate ids are listed once", assets.NewGroup(assets.GroupByOther, a("1"), a("1")), 0, []string{"1"}},
		{"cover index out of range", assets.NewGroup(assets.GroupByOther, a("1"), a("2")), 5, []string{"1", "2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.g.CoverIndex = tc.cover
			got, blocked := stackIDs(tc.g, newAssetIndex())
			if blocked {
				t.Fatalf("stackIDs reported an ambiguity")
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("got %v, want %v", got, tc.want)
				}
			}
		})
	}
}

// serverAsset builds an asset as it is indexed from the server's asset list.
func serverAsset(id string, size int64, checksum string, date time.Time) *assets.Asset {
	return &assets.Asset{
		ID:               id,
		File:             fshelper.FSName(nil, "X.jpg"),
		OriginalFileName: "X.jpg",
		FileSize:         int(size),
		Checksum:         checksum,
		CaptureDate:      date,
	}
}

func TestShouldUpload_replacedAssetStandsForItsReplacement(t *testing.T) {
	date := time.Date(2023, 11, 14, 22, 13, 20, 0, time.UTC)
	ii := newAssetIndex()
	uc := &UpCmd{}

	// the server has a small copy of X.jpg
	small := serverAsset("id-small", 1000, "sha-small", date)
	ii.add(small, false)

	// a bigger X.jpg replaces it, and the server copy is deleted
	big := localAsset("X.jpg", 2000, "sha-big", date)
	advice, err := ii.ShouldUpload(big, uc)
	if err != nil {
		t.Fatal(err)
	}
	if advice.Advice != SmallerOnServer || advice.ServerAsset != small {
		t.Fatalf("big: got %s, want SmallerOnServer for the small copy", advice.Advice)
	}
	big.ID = "id-big"
	ii.replaceAsset(big, small)

	// X(1).jpg, byte-identical to the deleted small copy, must not be matched to the deleted
	// asset: the replacement stands for it
	dup := localAsset("X(1).jpg", 1000, "sha-small", date)
	advice, err = ii.ShouldUpload(dup, uc)
	if err != nil {
		t.Fatal(err)
	}
	if advice.Advice != BetterOnServer || advice.ServerAsset != big {
		t.Errorf("X(1) by checksum: got %s for %v, want BetterOnServer for the replacement", advice.Advice, advice.ServerAsset)
	}

	// a same-named, same-dated copy found by name must be compared with the replacement too
	other := localAsset("X.jpg", 1000, "sha-other", date)
	advice, err = ii.ShouldUpload(other, uc)
	if err != nil {
		t.Fatal(err)
	}
	if advice.Advice != BetterOnServer || advice.ServerAsset != big {
		t.Errorf("X by name: got %s for %v, want BetterOnServer for the replacement", advice.Advice, advice.ServerAsset)
	}
}

func TestShouldUpload_duplicateOfAReplacedUploadIsNotAlreadyProcessed(t *testing.T) {
	date := time.Date(2023, 11, 14, 22, 13, 20, 0, time.UTC)
	ii := newAssetIndex()
	uc := &UpCmd{}

	// a small X.jpg was uploaded earlier in this run, from another directory
	small := localAsset("X.jpg", 1000, "sha-small", date)
	small.ID = "id-small"
	ii.addLocalAsset(small)

	// a bigger X.jpg replaces it
	big := localAsset("X.jpg", 2000, "sha-big", date)
	advice, err := ii.ShouldUpload(big, uc)
	if err != nil {
		t.Fatal(err)
	}
	if advice.Advice != SmallerOnServer || advice.ServerAsset != small {
		t.Fatalf("big: got %s, want SmallerOnServer for the small copy", advice.Advice)
	}
	big.ID = "id-big"
	ii.replaceAsset(big, small)

	// a duplicate of the small copy is one of the replacement, not an "already processed" copy of
	// the deleted upload
	dup := localAsset("X(1).jpg", 1000, "sha-small", date)
	advice, err = ii.ShouldUpload(dup, uc)
	if err != nil {
		t.Fatal(err)
	}
	if advice.Advice != BetterOnServer || advice.ServerAsset != big {
		t.Errorf("got %s for %v, want BetterOnServer for the replacement", advice.Advice, advice.ServerAsset)
	}
}

func TestStackIDs_resolvesReplacedIDs(t *testing.T) {
	a := func(id string) *assets.Asset { return &assets.Asset{ID: id} }
	ii := newAssetIndex()
	ii.replacedBy.Store("old", a("new"))
	g := assets.NewGroup(assets.GroupByOther, a("old"), a("new"), a("3"))
	got, blocked := stackIDs(g, ii)
	if blocked {
		t.Fatalf("stackIDs reported an ambiguity")
	}
	want := []string{"new", "3"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("got %v, want %v", got, want)
	}
	if g.Assets[0].ID != "old" {
		t.Errorf("stackIDs must not change the assets' IDs, got %q", g.Assets[0].ID)
	}
}

// A stacked server asset, or an asset edited on the server, is a version: it is kept and its
// stack primary is remembered for the merge. A plain copy is not a version.
func TestRecordVersionKeepsStackedAndEditedAssets(t *testing.T) {
	ii := newAssetIndex()

	ii.recordVersion(&immich.Asset{
		ID:    "id-stacked",
		Stack: &immich.AssetStack{ID: "stack-1", PrimaryAssetID: "id-primary"},
	})
	if !ii.serverVersions.Contains("id-stacked") {
		t.Errorf("the stacked server asset is not kept as a version")
	}
	if p, ok := ii.stackPrimaryByID.Load("id-stacked"); !ok || p != "id-primary" {
		t.Errorf("stack primary = %q, want id-primary", p)
	}

	ii.recordVersion(&immich.Asset{ID: "id-server-edit", IsEdited: true})
	if !ii.serverVersions.Contains("id-server-edit") {
		t.Errorf("the server-edited asset is not kept as a version")
	}

	ii.recordVersion(&immich.Asset{ID: "id-plain"})
	if ii.serverVersions.Contains("id-plain") {
		t.Errorf("a plain copy was classified as a version")
	}
}
