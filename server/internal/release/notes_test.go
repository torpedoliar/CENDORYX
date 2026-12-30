package release_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cendoryx/cendoryx/server/internal/release"
)

func TestParseNotesSections(t *testing.T) {
	raw := "[security]\r\n[id]\r\n" +
		"Pembaruan dipandu | Layar menuntun dari periksa sampai selesai.\r\n" +
		"Kembali sendiri | Versi lama dipasang lagi, gagal | aman.\r\n" +
		"\r\n" +
		"[en]\n" +
		"Guided update | Screen guides you from check to finish.\n" +
		"\n"

	got, err := release.ParseNotes(raw)
	if err != nil {
		t.Fatalf("ParseNotes: %v", err)
	}
	if !got.Security {
		t.Fatal("Security = false, want true")
	}
	wantID := []release.NoteItem{
		{Title: "Pembaruan dipandu", Text: "Layar menuntun dari periksa sampai selesai."},
		{Title: "Kembali sendiri", Text: "Versi lama dipasang lagi, gagal | aman."},
	}
	wantEN := []release.NoteItem{{Title: "Guided update", Text: "Screen guides you from check to finish."}}
	if len(got.ID) != len(wantID) || len(got.EN) != len(wantEN) {
		t.Fatalf("ID=%+v EN=%+v", got.ID, got.EN)
	}
	for i := range wantID {
		if got.ID[i] != wantID[i] {
			t.Fatalf("ID[%d]=%+v want %+v", i, got.ID[i], wantID[i])
		}
	}
	if got.EN[0] != wantEN[0] {
		t.Fatalf("EN[0]=%+v want %+v", got.EN[0], wantEN[0])
	}

	noSec, err := release.ParseNotes("[id]\nA | B\n[en]\nA | B\n")
	if err != nil || noSec.Security {
		t.Fatalf("without security: notes=%+v err=%v", noSec, err)
	}
}

func TestParseNotesLegacyTextUnchanged(t *testing.T) {
	legacy := "Cendoryx release 0.5.0 (stable)\nPerbaikan cadangan & peta [Indonesia]."
	got, err := release.ParseNotes(legacy)
	if err != nil {
		t.Fatalf("ParseNotes legacy: %v", err)
	}
	if got.Security || len(got.ID) != 1 || len(got.EN) != 1 {
		t.Fatalf("legacy notes = %+v", got)
	}
	if got.ID[0].Title != "" || got.ID[0].Text != legacy || got.EN[0] != got.ID[0] {
		t.Fatalf("legacy notes not kept verbatim: %+v", got)
	}

	empty, err := release.ParseNotes("")
	if err != nil || empty.Security || len(empty.ID) != 0 || len(empty.EN) != 0 {
		t.Fatalf("empty notes = %+v, err=%v", empty, err)
	}
}

func TestParseNotesRejectsBadFormat(t *testing.T) {
	tooLong := "[id]\nA | " + strings.Repeat("n", 8192-8) + "\n[en]\nA | " + strings.Repeat("n", 8192-8) + "\n"
	cases := map[string]string{
		"security not first": "[id]\nA | B\n[en]\nA | B\n[security]\n",
		"unknown marker":     "[id]\nA | B\n[fr]\nA | B\n",
		"missing en":         "[id]\nA | B\n",
		"missing id":         "[en]\nA | B\n",
		"empty section":      "[security]\n[id]\n[en]\nA | B\n",
		"security only":      "[security]\n",
		"security no items":  "[security]\n[id]\n[en]\n",
		"security then junk": "[security]\nintro\n[id]\nA | B\n[en]\nA | B\n",
		"no pipe":            "[id]\njudul saja\n[en]\nA | B\n",
		"empty title":        "[id]\n | teks\n[en]\nA | B\n",
		"empty text":         "[id]\nJudul |\n[en]\nA | B\n",
		"text before marker": "intro\n[id]\nA | B\n[en]\nA | B\n",
		"duplicate id":       "[id]\nA | B\n[id]\nC | D\n[en]\nA | B\n",
		"id after en":        "[en]\nA | B\n[id]\nC | D\n",
		"over 8192":          tooLong,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if got, err := release.ParseNotes(raw); err == nil {
				t.Fatalf("ParseNotes accepted bad format: %+v", got)
			}
		})
	}
	if _, err := release.ParseNotes("[id]\nA | B\n[en]\nA | B\n"); err != nil {
		t.Fatalf("well-formed notes rejected: %v", err)
	}
	if _, err := release.ParseNotes(strings.Repeat("n", 8192)); err != nil {
		t.Fatalf("legacy notes at 8192 chars rejected: %v", err)
	}
}

func TestPrepareNotesSecurityFlag(t *testing.T) {
	body := "[id]\nJudul | Teks\n[en]\nTitle | Text"
	got, err := release.PrepareNotes(body, true)
	if err != nil {
		t.Fatalf("PrepareNotes: %v", err)
	}
	if !strings.HasPrefix(got, "[security]\n[id]\n") {
		t.Fatalf("PrepareNotes = %q", got)
	}
	again, err := release.PrepareNotes(got, true)
	if err != nil || again != got {
		t.Fatalf("PrepareNotes doubled security: %q err=%v", again, err)
	}
	notes, err := release.ParseNotes(got)
	if err != nil || !notes.Security {
		t.Fatalf("parsed prepared notes = %+v err=%v", notes, err)
	}
	if plain, err := release.PrepareNotes("Cendoryx release 0.6.0 (stable)", false); err != nil || plain != "Cendoryx release 0.6.0 (stable)" {
		t.Fatalf("legacy plain notes rejected: %q err=%v", plain, err)
	}
	if _, err := release.PrepareNotes("Cendoryx release 0.6.0 (stable)", true); err == nil {
		t.Fatal("security flag with unmarked legacy notes accepted, want format error")
	}
	if _, err := release.PrepareNotes("[id]\nrusak\n[en]\nA | B\n", true); err == nil {
		t.Fatal("security flag with malformed marked notes accepted, want format error")
	}
	if _, err := release.PrepareNotes("", false); err != nil {
		t.Fatalf("empty notes rejected: %v", err)
	}
}

// legacyManifest050 mirrors the Manifest struct of release CLI/server 0.5.0: it has no
// field for the security marker, so notes are the only place it can travel (finding F1).
type legacyManifest050 struct {
	FormatVersion  int                     `json:"format_version"`
	Product        string                  `json:"product"`
	Version        string                  `json:"version"`
	Channel        string                  `json:"channel"`
	MinFromVersion string                  `json:"min_from_version,omitempty"`
	ReleasedAt     string                  `json:"released_at"`
	Notes          string                  `json:"notes,omitempty"`
	Android        *release.AndroidMeta    `json:"android,omitempty"`
	Artifacts      []release.ArtifactSpec  `json:"artifacts"`
	Signature      *release.SignatureBlock `json:"signature,omitempty"`
}

func TestNewNotesManifestVerifiesWithLegacy050Struct(t *testing.T) {
	priv, kr := genTestReleaseKeys(t, "r1")
	dir := t.TempDir()
	art := writeTestArtifact(t, dir, "cendoryx-0.6.0-linux-amd64-online.tar.gz", []byte("pkg"))

	prepared, err := release.PrepareNotes("[id]\nPerbaikan | Cadangan aman.\n[en]\nFix | Safe backups.", true)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := release.SignManifest(release.Manifest{
		FormatVersion: release.FormatVersion,
		Product:       release.ProductCendoryx,
		Version:       "0.6.0",
		Channel:       release.ChannelStable,
		ReleasedAt:    "2026-12-30T12:00:00Z",
		Notes:         prepared,
		Artifacts:     []release.ArtifactSpec{art},
	}, "r1", priv)
	if err != nil {
		t.Fatalf("SignManifest: %v", err)
	}

	raw, err := json.Marshal(signed)
	if err != nil {
		t.Fatal(err)
	}
	// 0.5.0 reads the document into its own struct and writes it back before verifying.
	var legacy legacyManifest050
	if err := json.Unmarshal(raw, &legacy); err != nil {
		t.Fatalf("legacy unmarshal: %v", err)
	}
	roundTrip, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	var reread release.Manifest
	if err := json.Unmarshal(roundTrip, &reread); err != nil {
		t.Fatal(err)
	}
	if err := release.VerifyManifest(reread, kr); err != nil {
		t.Fatalf("manifest with new notes fails verification after legacy round trip: %v", err)
	}
	notes, err := release.ParseNotes(reread.Notes)
	if err != nil || !notes.Security || len(notes.ID) != 1 || len(notes.EN) != 1 {
		t.Fatalf("notes after legacy round trip = %+v err=%v", notes, err)
	}
	if reread.Notes != prepared {
		t.Fatalf("notes changed by legacy struct: %q want %q", reread.Notes, prepared)
	}
}
