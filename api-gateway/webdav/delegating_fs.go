package webdav

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"strings"

	"golang.org/x/net/webdav"
	"umbasa.net/seraph/file-provider/fileprovider"
	"umbasa.net/seraph/messaging"
	"umbasa.net/seraph/shares/shares"
	"umbasa.net/seraph/spaces/spaces"
)

type delegatingFs struct {
	server  *webDavServer
	log     slog.Logger
	sweeper *stagingSweeper
}

var _ webdav.FileSystem = &delegatingFs{}

func (f *delegatingFs) Mkdir(ctx context.Context, name string, perm os.FileMode) error {
	fs, path, err := f.getFsAndPath(ctx, "MkDir", name)
	if err != nil {
		return err
	}
	return fs.Mkdir(ctx, path, perm)
}

func (f *delegatingFs) OpenFile(ctx context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	fs, path, err := f.getFsAndPath(ctx, "OpenFile", name)
	if err != nil {
		return nil, err
	}
	return fs.OpenFile(ctx, path, flag, perm)
}

func (f *delegatingFs) RemoveAll(ctx context.Context, name string) error {
	fs, path, err := f.getFsAndPath(ctx, "RemoveAll", name)
	if err != nil {
		return err
	}
	return fs.RemoveAll(ctx, path)
}

func (f *delegatingFs) Rename(ctx context.Context, oldName, newName string) error {
	//TODO: rename across providers!?
	oldMode, oldProvider, _ := getModeAndProviderAndPath(oldName)
	newMode, newProvider, newPath := getModeAndProviderAndPath(newName)
	if oldMode != newMode || oldProvider != newProvider {
		return fs.ErrInvalid
	}
	fs, path, err := f.getFsAndPath(ctx, "Rename", oldName)
	if err != nil {
		return err
	}
	return fs.Rename(ctx, path, newPath)
}

func (f *delegatingFs) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	fs, path, err := f.getFsAndPath(ctx, "Stat", name)
	if err != nil {
		return nil, err
	}
	return fs.Stat(ctx, path)
}

func (f *delegatingFs) getFsAndPath(ctx context.Context, op string, name string) (webdav.FileSystem, string, error) {
	mode, providerId, path := getModeAndProviderAndPath(name)
	f.log.Debug("delegating "+op, "mode", mode, "providerId", providerId, "path", path)

	switch mode {

	// "path" mode
	case "p":
		if providerId == "" {
			fs, err := f.getSpacesFs(ctx)
			return fs, path, err
		}

		resolvedProviderId, resolvedPath, readOnly, err := f.resolveSpace(ctx, providerId, path)
		if err != nil {
			return nil, "", err
		}
		if resolvedProviderId == "" {
			return nil, "", fs.ErrNotExist
		}

		f.log.Debug(fmt.Sprintf("resolved %s:%s to %s:%s", providerId, path, resolvedProviderId, resolvedPath), "providerId", providerId, "path", path, "resolvedProviderId", resolvedProviderId, "resolvedPath", resolvedPath)

		return f.providerFs(resolvedProviderId, readOnly), resolvedPath, nil

	// "share mode"
	case "s":
		resolveRes, err := f.resolveShareResponse(ctx, providerId, path)
		if err != nil {
			return nil, "", err
		}

		if resolveRes.ProviderId == "" {
			if len(resolveRes.Entries) == 0 {
				// an unknown share, or a share whose root has no reachable entry
				return nil, "", fs.ErrNotExist
			}
			// a share that presents its items as a folder: serve its root
			// as a read-only virtual directory of the reachable entries
			// (built once per request)
			cache := shareCacheFrom(ctx)
			rootFs := cache.root(providerId)
			if rootFs == nil {
				rootFs, err = newShareRootFs(ctx, resolveRes.Entries, func(ctx context.Context, name string) (fs.FileInfo, error) {
					entryRes, err := f.resolveShareResponse(ctx, providerId, name)
					if err != nil {
						return nil, err
					}
					if entryRes.ProviderId == "" {
						return nil, fs.ErrNotExist
					}
					return f.providerFs(entryRes.ProviderId, entryRes.ReadOnly).Stat(ctx, entryRes.Path)
				})
				if err != nil {
					return nil, "", err
				}
				cache.setRoot(providerId, rootFs)
			}
			f.log.Debug("serving virtual share root", "shareId", providerId, "entries", len(rootFs.entries))
			return rootFs, providerId, nil
		}

		f.log.Debug(fmt.Sprintf("resolved %s:%s to %s:%s", providerId, path, resolveRes.ProviderId, resolveRes.Path), "providerId", providerId, "path", path, "resolvedProviderId", resolveRes.ProviderId, "resolvedPath", resolveRes.Path)

		return f.providerFs(resolveRes.ProviderId, resolveRes.ReadOnly), resolveRes.Path, nil

	// invalid mode
	default:
		return nil, "", fs.ErrNotExist
	}

}

// providerFs stacks the file provider client with staged PUT handling and the
// access restrictions of the space or share it was resolved from.
//
// [atomicPutFs] sits below [fileprovider.LimitedFs] on purpose: on a read-only
// mount the open flags are reduced to O_RDONLY before they reach the decorator,
// so a write is refused by the mount instead of failing on an attempt to create
// a staging file.
func (f *delegatingFs) providerFs(providerId string, readOnly bool) webdav.FileSystem {
	staged := &atomicPutFs{
		FileSystem: f.server.getClient(providerId),
		log:        &f.log,
		sweeper:    f.sweeper,
	}
	return &fileprovider.LimitedFs{
		FileSystem: staged,
		ReadOnly:   readOnly,
	}
}

func getModeAndProviderAndPath(p string) (string, string, string) {
	split := strings.SplitN(strings.TrimPrefix(p, "/"), "/", 3)

	if len(split) == 1 {
		return split[0], "", ""
	}

	if len(split) == 2 {
		return split[0], split[1], ""
	}

	if len(split) == 3 {
		return split[0], split[1], split[2]
	}

	return "", "", ""
}

func (f *delegatingFs) getSpacesFs(ctx context.Context) (webdav.FileSystem, error) {
	userId := f.server.auth.GetUserId(ctx)

	spaces, err := spaces.GetSpacesForUser(ctx, f.server.nc, userId)
	if err != nil {
		return nil, err
	}

	if len(spaces) == 0 {
		f.log.Warn("no spaces found for user " + userId)
	}

	return &spacesFileSystem{f.server, spaces}, nil
}

func (f *delegatingFs) resolveSpace(ctx context.Context, spaceProviderId string, filePath string) (string, string, bool, error) {
	cache := ctx.Value(spaceResolveCacheKey{}).(map[string]spaces.SpaceResolveResponse)
	var res spaces.SpaceResolveResponse
	if fromCache, ok := cache[spaceProviderId]; ok {
		res = fromCache
	} else {
		userId := f.server.auth.GetUserId(ctx)
		req := spaces.SpaceResolveRequest{
			UserId:          userId,
			SpaceProviderId: spaceProviderId,
		}
		err := messaging.Request(ctx, f.server.nc, spaces.SpaceResolveTopic, messaging.Json(&req), messaging.Json(&res))
		if err != nil {
			return "", "", false, fmt.Errorf("unable to resolve space %s for user %s: %w", spaceProviderId, userId, err)
		}
		if res.Error != "" {
			return "", "", false, fmt.Errorf("unable to resolve space %s for user %s: %w", spaceProviderId, userId, errors.New(res.Error))
		}
		cache[spaceProviderId] = res
	}

	return res.ProviderId, path.Join(res.Path, filePath), res.ReadOnly, nil
}

func (f *delegatingFs) resolveShareResponse(ctx context.Context, shareId string, filePath string) (shares.ShareResolveResponse, error) {
	cache := shareCacheFrom(ctx)
	var resolveRes shares.ShareResolveResponse
	if fromCache, ok := cache.get(shareId + filePath); ok {
		return fromCache, nil
	}
	resolveReq := shares.ShareResolveRequest{
		ShareId: shareId,
		Path:    filePath,
	}
	err := messaging.Request(ctx, f.server.nc, shares.ShareResolveTopic, messaging.Json(&resolveReq), messaging.Json(&resolveRes))
	if err != nil {
		return shares.ShareResolveResponse{}, err
	}
	if resolveRes.Error != "" {
		return shares.ShareResolveResponse{}, errors.New(resolveRes.Error)
	}
	cache.put(shareId+filePath, resolveRes)
	return resolveRes, nil
}
