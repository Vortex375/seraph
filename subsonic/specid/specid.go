// SPDX-License-Identifier: GPL-3.0-only
//
// Copied from gonic (https://github.com/sentriz/gonic), commit
// d8798a7292214d6467515f903a11f13c6e253f3c, file
// server/ctrlsubsonic/specid/ids.go.
//
// Copyright (c) the gonic authors. gonic is free software: you can redistribute it
// and/or modify it under the terms of the GNU General Public License as published
// by the Free Software Foundation, either version 3 of the License, or (at your
// option) any later version. gonic is distributed in the hope that it will be
// useful, but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the GNU General Public
// License for more details.
//
// Seraph is AGPL-3.0; combining it with GPL-3.0 code is permitted under
// AGPL-3.0 section 13 (see specs/001-subsonic-music-library/research.md R1).
//
// Adapted from gonic's integer-based, dash-separated id scheme to the Seraph id
// formats defined in specs/001-subsonic-music-library/contracts/subsonic-api.md
// ("Id formats"): song and playlist are 24-hex ObjectIDs, albums are
// `al-<20 hex>`, artists are `ar-<20 hex>` and directories are
// `d:<base64url(musicFolderId + "/" + relPath)>`. Cover-art ids are song, album
// or artist ids, so no separate kind exists for them.

package specid

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

var (
	ErrBadLength   = errors.New("wrong hex length")
	ErrBadHexDigit = errors.New("bad hex digit")
	ErrBadPrefix   = errors.New("bad id prefix")
	ErrBadDir      = errors.New("bad directory id")
	ErrBadJSON     = errors.New("bad JSON")
)

// IDT identifies the kind of a Subsonic id.
type IDT string

const (
	// ObjectID is the kind of both song and playlist ids: per the contract
	// both are plain 24-hex ObjectIDs, so they cannot be told apart from the
	// id string alone.
	ObjectID IDT = ""
	Album    IDT = "al"
	Artist   IDT = "ar"
	// Directory is the kind of directory ids: `d:` followed by the
	// base64url (URL-safe, unpadded) encoding of `musicFolderId + "/" +
	// relPath`. A Music Folder root is its own id: it encodes only the
	// musicFolderId, with no "/" and no relPath.
	Directory IDT = "d"
	// separator between the prefix and the value of album/artist ids.
	separator = "-"
)

// ID is a parsed Subsonic id. For ObjectID, Album and Artist, Value is the
// hex part after any prefix. For Directory, Value is the raw decoded payload
// (`musicFolderId + "/" + relPath`, or just `musicFolderId` for a Music
// Folder root).
//
//nolint:musttag
type ID struct {
	Type  IDT
	Value string
}

// New parses any Seraph Subsonic id string. Directory ids carry the `d:`
// prefix, album ids the `al-` prefix and artist ids the `ar-` prefix; song and
// playlist ids are plain 24-hex ObjectIDs.
func New(in string) (ID, error) {
	switch {
	case strings.HasPrefix(in, string(Directory)+":"):
		return parseDirectory(in)
	case strings.HasPrefix(in, string(Album)+separator):
		return parsePrefixed(in, Album, 20)
	case strings.HasPrefix(in, string(Artist)+separator):
		return parsePrefixed(in, Artist, 20)
	default:
		if err := checkHex(in, 24); err != nil {
			return ID{}, err
		}
		return ID{Type: ObjectID, Value: in}, nil
	}
}

func parsePrefixed(in string, kind IDT, n int) (ID, error) {
	value, ok := strings.CutPrefix(in, string(kind)+separator)
	if !ok {
		return ID{}, fmt.Errorf("%q: %w", in, ErrBadPrefix)
	}
	if err := checkHex(value, n); err != nil {
		return ID{}, fmt.Errorf("%q: %w", in, err)
	}
	return ID{Type: kind, Value: value}, nil
}

func parseDirectory(in string) (ID, error) {
	payload, err := base64.URLEncoding.WithPadding(base64.NoPadding).
		DecodeString(strings.TrimPrefix(in, string(Directory)+":"))
	if err != nil {
		return ID{}, fmt.Errorf("%q: %w", in, fmt.Errorf("%w: %w", ErrBadDir, err))
	}
	return ID{Type: Directory, Value: string(payload)}, nil
}

// NewObjectID builds a song or playlist id from a 24-hex ObjectID.
func NewObjectID(hex string) (ID, error) {
	if err := checkHex(hex, 24); err != nil {
		return ID{}, err
	}
	return ID{Type: ObjectID, Value: hex}, nil
}

// NewAlbumID builds an album id from a 20-hex value.
func NewAlbumID(hex string) (ID, error) {
	return parsePrefixed(string(Album)+separator+hex, Album, 20)
}

// NewArtistID builds an artist id from a 20-hex value.
func NewArtistID(hex string) (ID, error) {
	return parsePrefixed(string(Artist)+separator+hex, Artist, 20)
}

// NewDirectoryID builds a directory id. relPath is relative to the music
// folder; an empty relPath yields the music folder's own root id.
func NewDirectoryID(musicFolderID, relPath string) (ID, error) {
	if musicFolderID == "" {
		return ID{}, fmt.Errorf("empty music folder id: %w", ErrBadDir)
	}
	payload := musicFolderID
	if relPath != "" {
		payload += "/" + relPath
	}
	return ID{Type: Directory, Value: payload}, nil
}

// FolderID returns the music folder id of a directory id.
func (i ID) FolderID() (string, error) {
	if i.Type != Directory {
		return "", fmt.Errorf("not a directory id: %w", ErrBadDir)
	}
	folderID, _, _ := strings.Cut(i.Value, "/")
	if folderID == "" {
		return "", fmt.Errorf("empty music folder id: %w", ErrBadDir)
	}
	return folderID, nil
}

// RelPath returns the path of a directory id relative to its music folder. It
// is empty for a Music Folder root, which is its own id.
func (i ID) RelPath() (string, error) {
	if i.Type != Directory {
		return "", fmt.Errorf("not a directory id: %w", ErrBadDir)
	}
	_, relPath, _ := strings.Cut(i.Value, "/")
	return relPath, nil
}

// IsDirectory reports whether the id is a directory (`d:`) id.
func (i ID) IsDirectory() bool {
	return i.Type == Directory
}

func (i ID) String() string {
	switch i.Type {
	case ObjectID:
		return i.Value
	case Album, Artist:
		return string(i.Type) + separator + i.Value
	case Directory:
		return string(Directory) + ":" + base64.URLEncoding.WithPadding(base64.NoPadding).EncodeToString([]byte(i.Value))
	}
	return ""
}

func (i ID) MarshalJSON() ([]byte, error) {
	return json.Marshal(i.String())
}

func (i *ID) UnmarshalJSON(data []byte) error {
	if len(data) <= 2 {
		return fmt.Errorf("too short: %w", ErrBadJSON)
	}
	id, err := New(string(data[1 : len(data)-1])) // Strip quotes
	if err != nil {
		return err
	}
	*i = id
	return nil
}

func (i ID) MarshalText() ([]byte, error) {
	return []byte(i.String()), nil
}

// checkHex reports whether s is exactly n lowercase-or-uppercase hex digits.
func checkHex(s string, n int) error {
	if len(s) != n {
		return fmt.Errorf("%q: %w", s, ErrBadLength)
	}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		case r >= 'A' && r <= 'F':
		default:
			return fmt.Errorf("%q: %w", s, ErrBadHexDigit)
		}
	}
	return nil
}
