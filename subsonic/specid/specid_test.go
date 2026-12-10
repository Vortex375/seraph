package specid

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestObjectIDSongPlaylist(t *testing.T) {
	const valid = "6650f1c9a1f2e3d4c5b6a789"
	id, err := New(valid)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id.Type != ObjectID {
		t.Errorf("Type = %q, want %q", id.Type, ObjectID)
	}
	if id.String() != valid {
		t.Errorf("String() = %q, want %q", id.String(), valid)
	}

	// song and playlist ids are the same 24-hex format.
	playlist, err := NewObjectID(valid)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if playlist.String() != valid {
		t.Errorf("playlist String() = %q, want %q", playlist.String(), valid)
	}

	for _, bad := range []string{
		"",                          // empty
		"6650f1c9a1f2e3d4c5b6",      // 22 hex, too short
		"6650f1c9a1f2e3d4c5b6a7890", // 25 hex, too long
		"6650f1c9a1f2e3d4c5b6a78g",  // not hex
		"6650f1c9a1f2e3d4c5b6a 89",  // space
	} {
		if _, err := New(bad); !errors.Is(err, ErrBadLength) && !errors.Is(err, ErrBadHexDigit) {
			t.Errorf("New(%q) error = %v, want bad length or hex digit", bad, err)
		}
	}
}

func TestAlbumArtistID(t *testing.T) {
	const hex = "6650f1c9a1f2e3d4c5b6" // 20 hex
	for _, kind := range []IDT{Album, Artist} {
		s := string(kind) + "-" + hex
		id, err := New(s)
		if err != nil {
			t.Fatalf("New(%q): unexpected error: %v", s, err)
		}
		if id.Type != kind {
			t.Errorf("Type = %q, want %q", id.Type, kind)
		}
		if id.Value != hex {
			t.Errorf("Value = %q, want %q", id.Value, hex)
		}
		if id.String() != s {
			t.Errorf("String() = %q, want %q", id.String(), s)
		}
	}

	// wrong prefix, wrong length, bad hex
	for _, bad := range []string{
		"al-" + hex[:19],        // too short
		"al-" + hex + "0",       // too long
		"al-" + hex[:19] + "zz", // bad hex digits
		"xy-" + hex,             // unknown prefix falls through to ObjectID, which fails
		"al" + hex,              // no separator
	} {
		if _, err := New(bad); err == nil {
			t.Errorf("New(%q) unexpectedly succeeded", bad)
		}
	}

	if _, err := NewAlbumID("zz50f1c9a1f2e3d4c5b6"); !errors.Is(err, ErrBadHexDigit) {
		t.Errorf("NewAlbumID bad hex: %v", err)
	}
	if _, err := NewArtistID(hex[:19]); !errors.Is(err, ErrBadLength) {
		t.Errorf("NewArtistID short: %v", err)
	}
}

func TestDirectoryIDRoundTrip(t *testing.T) {
	const folderID = "6650f1c9a1f2e3d4c5b6" // musicFolderId is a 24-hex ObjectID

	tests := []struct {
		name    string
		relPath string
	}{
		{"music folder root", ""},
		{"nested path", "Rock/Album"},
		{"non-ASCII path", "Kaffee ☕/Bücher"},
		{"path with spaces and slashes", "a b/c d/e"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id, err := NewDirectoryID(folderID, tc.relPath)
			if err != nil {
				t.Fatalf("NewDirectoryID: %v", err)
			}
			s := id.String()
			if len(s) < 2 || s[:2] != "d:" {
				t.Fatalf("String() = %q, missing d: prefix", s)
			}

			got, err := New(s)
			if err != nil {
				t.Fatalf("New(%q): %v", s, err)
			}
			if got.Type != Directory {
				t.Errorf("Type = %q, want %q", got.Type, Directory)
			}
			if got.String() != s {
				t.Errorf("round-trip String() = %q, want %q", got.String(), s)
			}
			folderIDGot, err := got.FolderID()
			if err != nil {
				t.Fatalf("FolderID: %v", err)
			}
			if folderIDGot != folderID {
				t.Errorf("FolderID = %q, want %q", folderIDGot, folderID)
			}
			relPathGot, err := got.RelPath()
			if err != nil {
				t.Fatalf("RelPath: %v", err)
			}
			if relPathGot != tc.relPath {
				t.Errorf("RelPath = %q, want %q", relPathGot, tc.relPath)
			}
		})
	}

	// base64url, no padding: url-safe alphabet only, no '=' padding
	id, err := NewDirectoryID(folderID, "a?b/c#d")
	if err != nil {
		t.Fatalf("NewDirectoryID: %v", err)
	}
	encoded := id.String()[2:]
	if encoded == "" {
		t.Fatal("empty encoding")
	}
	for _, r := range encoded {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			t.Errorf("encoded dir id %q contains non-base64url char %q", encoded, r)
		}
	}

	if _, err := New("d:not!base64"); err == nil {
		t.Error("New(d:not!base64) unexpectedly succeeded")
	}
	if _, err := NewDirectoryID("", "x"); err == nil {
		t.Error("NewDirectoryID with empty folder id unexpectedly succeeded")
	}
}

func TestDirectoryDetectionDistinguishesKinds(t *testing.T) {
	const hex24 = "6650f1c9a1f2e3d4c5b6a789"
	samples := map[string]IDT{
		hex24:                                ObjectID,
		"al-6650f1c9a1f2e3d4c5b6":            Album,
		"ar-6650f1c9a1f2e3d4c5b6":            Artist,
		"d:" + "NjY1MGYxYzlhMWYyZTNkNGM1YjY": Directory,
	}
	for s, want := range samples {
		id, err := New(s)
		if err != nil {
			t.Fatalf("New(%q): %v", s, err)
		}
		if id.Type != want {
			t.Errorf("New(%q).Type = %q, want %q", s, id.Type, want)
		}
		if got := id.IsDirectory(); got != (want == Directory) {
			t.Errorf("New(%q).IsDirectory() = %v, want %v", s, got, want == Directory)
		}
	}
}

func TestIDJSONRoundTrip(t *testing.T) {
	for _, s := range []string{
		"6650f1c9a1f2e3d4c5b6a789",
		"al-6650f1c9a1f2e3d4c5b6",
		"ar-6650f1c9a1f2e3d4c5b6",
	} {
		id, err := New(s)
		if err != nil {
			t.Fatalf("New(%q): %v", s, err)
		}
		data, err := json.Marshal(id)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		var got ID
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatalf("Unmarshal(%s): %v", data, err)
		}
		if got.String() != s {
			t.Errorf("JSON round-trip = %q, want %q", got.String(), s)
		}
	}

	var bad ID
	if err := json.Unmarshal([]byte(`"al-zzz"`), &bad); err == nil {
		t.Error("Unmarshal of invalid id unexpectedly succeeded")
	}
}
