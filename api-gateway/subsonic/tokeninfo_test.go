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

package subsonic

import (
	"encoding/xml"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// This file covers the tokenInfo system method (contracts/subsonic-api.md
// "Supported methods": tokenInfo is apiKey-only and answered by the
// gateway) and the apiKeyAuthentication extension advertisement. The
// envelopes are decoded with local test structs so the tests assert the
// wire format, not the spec package's internals.

// tokenInfoEnvelope decodes the tokenInfo answer of the subsonic-response
// envelope: a tokenInfo element with the caller's username and boolean
// role attributes mirroring getUser's fixed roles.
type tokenInfoEnvelope struct {
	XMLName   xml.Name `xml:"subsonic-response"`
	Status    string   `xml:"status,attr"`
	TokenInfo struct {
		Username     string `xml:"username,attr"`
		StreamRole   bool   `xml:"streamRole,attr"`
		DownloadRole bool   `xml:"downloadRole,attr"`
		PlaylistRole bool   `xml:"playlistRole,attr"`
		CoverArtRole bool   `xml:"coverArtRole,attr"`
		AdminRole    bool   `xml:"adminRole,attr"`
		SettingsRole bool   `xml:"settingsRole,attr"`
		UploadRole   bool   `xml:"uploadRole,attr"`
		PodcastRole  bool   `xml:"podcastRole,attr"`
		ShareRole    bool   `xml:"shareRole,attr"`
		JukeboxRole  bool   `xml:"jukeboxRole,attr"`
	} `xml:"tokenInfo"`
}

// tokenInfoRoles are the fixed roles of every authenticated Subsonic user
// (contracts/subsonic-api.md, R11): the same set getUser reports.
var tokenInfoRoles = map[string]bool{
	"streamRole":   true,
	"downloadRole": true,
	"playlistRole": true,
	"coverArtRole": true,
	"adminRole":    false,
	"settingsRole": false,
	"uploadRole":   false,
	"podcastRole":  false,
	"shareRole":    false,
	"jukeboxRole":  false,
}

// An apiKey caller gets status ok with its username and the fixed roles,
// in both XML and JSON, and the call is never forwarded to the music
// service.
func TestTokenInfoForApiKeyCaller(t *testing.T) {
	store := newFakeApiKeyStore(map[string]string{testApiKey: testKeyOwner})
	r := newAuthMatrixRig(t, fakeAuth{userId: testSessionUserId}, store)

	rec := r.do(t, "tokenInfo", "v=1.16.1&c=DSub&apiKey="+testApiKey)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var env tokenInfoEnvelope
	require.NoError(t, xml.Unmarshal(rec.Body.Bytes(), &env))
	assert.Equal(t, "ok", env.Status)
	assert.Equal(t, testKeyOwner, env.TokenInfo.Username)
	assert.True(t, env.TokenInfo.StreamRole)
	assert.True(t, env.TokenInfo.DownloadRole)
	assert.True(t, env.TokenInfo.PlaylistRole)
	assert.True(t, env.TokenInfo.CoverArtRole)
	assert.False(t, env.TokenInfo.AdminRole)
	assert.False(t, env.TokenInfo.SettingsRole)
	assert.False(t, env.TokenInfo.UploadRole)
	assert.False(t, env.TokenInfo.PodcastRole)
	assert.False(t, env.TokenInfo.ShareRole)
	assert.False(t, env.TokenInfo.JukeboxRole)

	// JSON mirrors the same answer.
	rec = r.do(t, "tokenInfo", "v=1.16.1&c=DSub&f=json&apiKey="+testApiKey)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	resp := decodeJSON(t, rec.Body.String())["subsonic-response"].(map[string]any)
	require.Equal(t, "ok", resp["status"], rec.Body.String())
	ti, ok := resp["tokenInfo"].(map[string]any)
	require.True(t, ok, rec.Body.String())
	assert.Equal(t, testKeyOwner, ti["username"])
	for role, want := range tokenInfoRoles {
		assert.Equal(t, want, ti[role], "role %s", role)
	}

	assert.Empty(t, r.calls, "tokenInfo is answered by the gateway, never forwarded to the music service")
}

// A bearer/session caller (Seraph auth, no apiKey) is rejected with a
// generic error envelope; nothing is forwarded either way.
func TestTokenInfoRejectedForNonApiKeyCaller(t *testing.T) {
	r := newAuthMatrixRig(t, fakeAuth{userId: testSessionUserId}, newFakeApiKeyStore(nil))

	rec := r.doWithAuth(t, "tokenInfo", "v=1.16.1&c=DSub")
	assertSubsonicError(t, rec, 0, false)

	rec = r.doWithAuth(t, "tokenInfo", "v=1.16.1&c=DSub&f=json")
	assertSubsonicError(t, rec, 0, true)

	assert.Empty(t, r.calls, "nothing is forwarded for a non-apiKey tokenInfo call")
}

// getOpenSubsonicExtensions advertises exactly formPost v1 and
// apiKeyAuthentication v1 (contracts/subsonic-api.md "Extensions
// advertised"), in XML and JSON.
func TestGetOpenSubsonicExtensionsAdvertisesApiKeyAuthentication(t *testing.T) {
	r := newRig(t, fakeAuth{fail: true})

	rec := r.do(t, "getOpenSubsonicExtensions", "v=1.16.1&c=DSub")
	assertExtensions(t, rec, false)

	rec = r.do(t, "getOpenSubsonicExtensions", "v=1.16.1&c=DSub&f=json")
	assertExtensions(t, rec, true)

	assert.Empty(t, r.calls, "nothing is forwarded for getOpenSubsonicExtensions")
}
