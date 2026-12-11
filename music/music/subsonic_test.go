// Copyright © 2026 Benjamin Schmitz

// This file is part of Seraph <https://github.com/Vortex375/seraph>.

// Seraph is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License
// as published by the Free Software Foundation,
// either version 3 of the License, or (at your option)
// any later version.

// Seraph is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.

// You should have received a copy of the GNU Affero General Public License
// along with Seraph.  If not, see <http://www.gnu.org/licenses/>.

package music

import (
	"context"
	"encoding/json"
	"testing"
	"umbasa.net/seraph/music/musicapi"

	"umbasa.net/seraph/subsonic/spec"
)

// newDispatchProvider is a provider with just its dispatch table, enough for
// the methods that need no database.
func newDispatchProvider() *MusicProvider {
	m := &MusicProvider{}
	m.subsonicHandlers = buildSubsonicHandlers(m)
	return m
}

// dispatchFor dispatches with empty params for a fixed caller.
func dispatchFor(t *testing.T, method string) *musicapi.MusicSubsonicResponse {
	t.Helper()
	return newDispatchProvider().dispatchSubsonic(context.Background(), "alice", "testclient", method, nil)
}

// TestDispatchPing verifies ping answers with an empty success payload.
func TestDispatchPing(t *testing.T) {
	resp := dispatchFor(t, "ping")

	if resp.Error != nil {
		t.Fatalf("expected no error for ping, got: %+v", resp.Error)
	}
	var body spec.Response
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		t.Fatalf("ping body does not decode: %v", err)
	}
	if body.Licence != nil || body.User != nil {
		t.Errorf("expected no payload, got %s", resp.Body)
	}
}

// TestDispatchGetLicense verifies getLicense always reports a valid license.
func TestDispatchGetLicense(t *testing.T) {
	resp := dispatchFor(t, "getLicense")

	if resp.Error != nil {
		t.Fatalf("expected no error for getLicense, got: %+v", resp.Error)
	}
	var body struct {
		License spec.Licence `json:"license"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		t.Fatalf("failed to decode getLicense body: %v", err)
	}
	if !body.License.Valid {
		t.Error("expected getLicense to report valid=true")
	}
}

// TestDispatchGetUser verifies getUser ignores any username parameter and
// returns the caller's record with the fixed contract roles.
func TestDispatchGetUser(t *testing.T) {
	resp := newDispatchProvider().dispatchSubsonic(context.Background(), "alice", "testclient", "getUser",
		map[string][]string{"username": {"someone-else"}})

	if resp.Error != nil {
		t.Fatalf("expected no error for getUser, got: %+v", resp.Error)
	}
	var body struct {
		User spec.User `json:"user"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		t.Fatalf("failed to decode getUser body: %v", err)
	}
	user := body.User

	// Caller only: the username parameter must be ignored.
	if user.Username != "alice" {
		t.Errorf("expected username %q, got %q", "alice", user.Username)
	}

	// Roles per contracts/subsonic-api.md (R11).
	for _, tc := range []struct {
		name string
		got  bool
		want bool
	}{
		{"streamRole", user.StreamRole, true},
		{"downloadRole", user.DownloadRole, true},
		{"playlistRole", user.PlaylistRole, true},
		{"coverArtRole", user.CoverArtRole, true},
		{"adminRole", user.AdminRole, false},
		{"settingsRole", user.SettingsRole, false},
		{"uploadRole", user.UploadRole, false},
		{"podcastRole", user.PodcastRole, false},
		{"shareRole", user.ShareRole, false},
		{"jukeboxRole", user.JukeboxRole, false},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: expected %v, got %v", tc.name, tc.want, tc.got)
		}
	}
}

// TestPlaylistMethodsRegistered verifies the five playlist methods
// are part of the provider's dispatch table (no longer reported as error 0
// "not supported").
func TestPlaylistMethodsRegistered(t *testing.T) {
	table := buildSubsonicHandlers(&MusicProvider{})

	for _, method := range []string{
		"getPlaylists",
		"getPlaylist",
		"createPlaylist",
		"updatePlaylist",
		"deletePlaylist",
	} {
		if _, ok := table[method]; !ok {
			t.Errorf("%s must be registered in the dispatch table", method)
		}
	}
}

// TestDispatchUnsupportedMethods verifies that both unknown methods and
// known-but-unregistered methods return error code 0 with the exact message.
func TestDispatchUnsupportedMethods(t *testing.T) {
	for _, method := range []string{
		"fooBar",         // unknown method name
		"jukeboxControl", // known, unsupported
		"getScanStatus",  // known, unsupported
		"getPodcasts",    // known, unsupported
	} {
		resp := dispatchFor(t, method)

		if resp.Error == nil {
			t.Fatalf("%s: expected an error, got body %q", method, string(resp.Body))
		}
		if resp.Error.Code != 0 {
			t.Errorf("%s: expected error code 0, got %d", method, resp.Error.Code)
		}
		want := method + " is not supported by Seraph"
		if resp.Error.Message != want {
			t.Errorf("%s: expected message %q, got %q", method, want, resp.Error.Message)
		}
		if string(resp.Body) != "{}" {
			t.Errorf("%s: expected empty body, got %q", method, string(resp.Body))
		}
	}
}

// TestHandleSubsonicDelegates verifies MusicProvider.handleSubsonic delegates
// to the dispatcher: ping succeeds and unknown methods report as unsupported.
func TestHandleSubsonicDelegates(t *testing.T) {
	m := newDispatchProvider()

	resp := m.handleSubsonic(context.Background(), &musicapi.MusicSubsonicRequest{
		UserId: "alice",
		Client: "testclient",
		Method: "ping",
	})
	if resp.Error != nil {
		t.Fatalf("expected ping to succeed via handleSubsonic, got: %+v", resp.Error)
	}

	resp = m.handleSubsonic(context.Background(), &musicapi.MusicSubsonicRequest{
		UserId: "alice",
		Client: "testclient",
		Method: "fooBar",
		Params: map[string][]string{"k": {"v"}},
	})
	if resp.Error == nil {
		t.Fatal("expected an error for unknown method via handleSubsonic")
	}
	if resp.Error.Code != 0 || resp.Error.Message != "fooBar is not supported by Seraph" {
		t.Errorf("unexpected error: %+v", resp.Error)
	}
}
