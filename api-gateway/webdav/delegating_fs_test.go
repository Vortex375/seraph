// Copyright © 2026 Benjamin Schmitz

// This file is part of Seraph <https://github.com/Vortex375/seraph>.

// Seraph is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License
// as published by the Free Software Foundation,
// either version 3 of the License, or (at your option) any later version.

// Seraph is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.

// You should have received a copy of the GNU Affero General Public License
// along with Seraph.  If not, see <http://www.gnu.org/licenses/>.

package webdav

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"sync"
	"testing"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"umbasa.net/seraph/file-provider/fileprovider"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/shares/shares"
)

// newShareResolveRig starts an embedded NATS with a stubbed
// seraph.shares.resolves responder and returns a delegatingFs wired like the
// gateway wires it, plus the request context carrying the resolve cache.
func newShareResolveRig(t *testing.T, respond func(req shares.ShareResolveRequest) shares.ShareResolveResponse) (*delegatingFs, context.Context) {
	t.Helper()

	natsServer, err := server.NewServer(&server.Options{Port: server.RANDOM_PORT})
	require.NoError(t, err)
	natsServer.Start()
	t.Cleanup(natsServer.Shutdown)

	nc, err := nats.Connect(natsServer.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)

	_, err = nc.Subscribe(shares.ShareResolveTopic, func(msg *nats.Msg) {
		req := shares.ShareResolveRequest{}
		if err := json.Unmarshal(msg.Data, &req); err != nil {
			t.Errorf("shares resolve stub: decoding request: %v", err)
			return
		}
		data, err := json.Marshal(respond(req))
		if err != nil {
			t.Errorf("shares resolve stub: marshalling response: %v", err)
			return
		}
		if err := msg.Respond(data); err != nil {
			t.Errorf("shares resolve stub: responding: %v", err)
		}
	})
	require.NoError(t, err)

	log := logging.New(logging.Params{})
	slog := log.GetLogger("webdav.fs")
	fs := &delegatingFs{
		server:  &webDavServer{logger: log, nc: nc, clients: &sync.Map{}},
		log:     *slog,
		sweeper: newStagingSweeper(slog),
	}

	ctx := context.WithValue(context.Background(), shareResolveCacheKey{}, make(map[string]shares.ShareResolveResponse))
	return fs, ctx
}

// The review finding: the case "s" glue itself must be exercised. A share
// whose root resolve carries entries is served as the read-only virtual
// directory - listing, omission of unreachable entries, and refused
// mutations - through delegatingFs, not through shareRootFs in isolation.
func TestDelegatingFsShareRootServesVirtualDirectory(t *testing.T) {
	respond := func(req shares.ShareResolveRequest) shares.ShareResolveResponse {
		assert.Equal(t, "multi", req.ShareId)
		if req.Path == "" {
			return shares.ShareResolveResponse{
				ReadOnly: true,
				Entries: []shares.ShareEntry{
					{Name: "IMG_1.jpg", IsDir: false},
					{Name: "Docs", IsDir: true},
					{Name: "gone.txt", IsDir: false},
				},
			}
		}
		// the entry-level resolves: everything is reachable but gone.txt
		if req.Path == "gone.txt" {
			return shares.ShareResolveResponse{}
		}
		return shares.ShareResolveResponse{
			ProviderId: "prov-1",
			Path:       "/space/" + req.Path,
			ReadOnly:   true,
		}
	}
	dfs, ctx := newShareResolveRig(t, respond)

	// the glue serves the virtual root itself, not a provider file system
	rootFs, rootPath, err := dfs.getFsAndPath(ctx, "Stat", "s/multi")
	require.NoError(t, err)
	assert.IsType(t, &shareRootFs{}, rootFs)
	assert.Equal(t, "multi", rootPath)

	// the root stats as a read-only directory
	info, err := dfs.Stat(ctx, "s/multi")
	require.NoError(t, err)
	assert.True(t, info.IsDir())
	assert.Equal(t, fs.FileMode(0555), info.Mode())

	// listing shows the reachable entries only
	file, err := dfs.OpenFile(ctx, "s/multi", os.O_RDONLY, 0)
	require.NoError(t, err)
	infos, err := file.Readdir(-1)
	require.NoError(t, err)
	require.NoError(t, file.Close())
	require.Len(t, infos, 2, "the unreachable entry is omitted")
	assert.Equal(t, "IMG_1.jpg", infos[0].Name())
	assert.False(t, infos[0].IsDir())
	assert.Equal(t, "Docs", infos[1].Name())
	assert.True(t, infos[1].IsDir())

	// mutations and write opens against the root are refused
	assert.ErrorIs(t, dfs.Mkdir(ctx, "s/multi", 0755), fs.ErrPermission)
	assert.ErrorIs(t, dfs.RemoveAll(ctx, "s/multi"), fs.ErrPermission)
	// same provider on both sides, so the rename reaches the root fs
	assert.ErrorIs(t, dfs.Rename(ctx, "s/multi", "s/multi/newname"), fs.ErrPermission)
	_, err = dfs.OpenFile(ctx, "s/multi", os.O_WRONLY, 0644)
	assert.ErrorIs(t, err, fs.ErrPermission)
}

// A one-file share's root resolves to the file's triple, so the glue must
// serve the provider file system, never the virtual root.
func TestDelegatingFsOneFileShareIsNotVirtualRoot(t *testing.T) {
	respond := func(req shares.ShareResolveRequest) shares.ShareResolveResponse {
		assert.Equal(t, "single", req.ShareId)
		assert.Empty(t, req.Path, "a one-file share resolves its file at the root")
		return shares.ShareResolveResponse{
			ProviderId: "prov-1",
			Path:       "/space/photo.jpg",
			ReadOnly:   true,
		}
	}
	dfs, ctx := newShareResolveRig(t, respond)

	servedFs, servedPath, err := dfs.getFsAndPath(ctx, "Stat", "s/single")
	require.NoError(t, err)
	_, isVirtualRoot := servedFs.(*shareRootFs)
	assert.False(t, isVirtualRoot, "a one-file share must not be served as a virtual root")
	var _ *fileprovider.LimitedFs = servedFs.(*fileprovider.LimitedFs)
	assert.Equal(t, "/space/photo.jpg", servedPath)
}

// A root whose entries are all unreachable answers fs.ErrNotExist, and an
// unknown share does too.
func TestDelegatingFsRootWithoutReachableEntries(t *testing.T) {
	respond := func(req shares.ShareResolveRequest) shares.ShareResolveResponse {
		if req.ShareId == "unknown" {
			return shares.ShareResolveResponse{}
		}
		if req.Path == "" {
			return shares.ShareResolveResponse{
				Entries: []shares.ShareEntry{{Name: "a.txt"}, {Name: "b.txt"}},
			}
		}
		// neither entry resolves
		return shares.ShareResolveResponse{}
	}
	dfs, ctx := newShareResolveRig(t, respond)

	_, _, err := dfs.getFsAndPath(ctx, "Stat", "s/empty")
	assert.ErrorIs(t, err, fs.ErrNotExist)

	_, _, err = dfs.getFsAndPath(ctx, "Stat", "s/unknown")
	assert.ErrorIs(t, err, fs.ErrNotExist)
}
