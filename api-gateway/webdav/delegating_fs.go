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
	oldRes, newRes, err := f.resolveRename(ctx, oldName, newName)
	if err != nil {
		return err
	}
	return oldRes.fs.Rename(ctx, oldRes.path, newRes.path)
}

// resolveRename resolves both names of a rename and refuses one that is not possible.
func (f *delegatingFs) resolveRename(ctx context.Context, oldName, newName string) (oldRes, newRes resolvedName, err error) {
	//TODO: rename across providers!?
	oldMode, oldProvider, oldRel := getModeAndProviderAndPath(oldName)
	newMode, newProvider, newRel := getModeAndProviderAndPath(newName)
	if oldMode != newMode || oldProvider != newProvider {
		return oldRes, newRes, fs.ErrInvalid
	}
	// both names are resolved the same way, so the destination is confined to
	// the same Space or share as the source
	oldRes, err = f.resolveName(ctx, "Rename", oldName)
	if err != nil {
		return oldRes, newRes, err
	}
	newRes, err = f.resolveName(ctx, "Rename", newName)
	if err != nil {
		return oldRes, newRes, err
	}
	switch {
	case oldRes.virtual || newRes.virtual:
		err = fs.ErrPermission
	case oldRes.providerId != newRes.providerId:
		err = fs.ErrInvalid
	case oldRes.readOnly || newRes.readOnly:
		err = fs.ErrPermission
	// the root of a Space cannot be renamed or be the target of a rename
	case oldMode == "p" && (oldRel == "" || newRel == ""):
		err = fs.ErrPermission
	case pathsOverlap(oldRes.path, newRes.path):
		err = fs.ErrInvalid
	}
	return oldRes, newRes, err
}

// checkMove reports why a MOVE would fail. [webdav.Handler] deletes an existing
// destination before it calls Rename, so a move that is bound to fail must be
// refused before the handler runs or the destination is lost.
func (f *delegatingFs) checkMove(ctx context.Context, src, dst string) error {
	srcRes, _, err := f.resolveRename(ctx, src, dst)
	if err != nil {
		return err
	}
	_, err = srcRes.fs.Stat(ctx, srcRes.path)
	return err
}

// checkCopy refuses a COPY between a folder and its own parent or child: the
// handler deletes the destination first, and the source with it or part of it.
func (f *delegatingFs) checkCopy(ctx context.Context, src, dst string) error {
	if pathsOverlap(src, dst) {
		return fs.ErrInvalid
	}
	srcRes, err := f.resolveName(ctx, "Copy", src)
	if err != nil {
		return err
	}
	dstRes, err := f.resolveName(ctx, "Copy", dst)
	if err != nil {
		return err
	}
	// different names can lead to the same place: two Spaces or share items may
	// cover the same folder
	if !srcRes.virtual && srcRes.providerId == dstRes.providerId && pathsOverlap(srcRes.path, dstRes.path) {
		return fs.ErrInvalid
	}
	return nil
}

// pathsOverlap reports whether a and b are the same path or one contains the other.
func pathsOverlap(a, b string) bool {
	a = strings.TrimSuffix(path.Clean("/"+a), "/") + "/"
	b = strings.TrimSuffix(path.Clean("/"+b), "/") + "/"
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

func (f *delegatingFs) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	fs, path, err := f.getFsAndPath(ctx, "Stat", name)
	if err != nil {
		return nil, err
	}
	return fs.Stat(ctx, path)
}

// resolvedName is a WebDAV name resolved to its Space or share.
type resolvedName struct {
	// virtual marks the spaces listing and a virtual share root: fs is then a
	// read-only or listing file system, not a file provider
	virtual    bool
	providerId string // physical file provider; empty when virtual
	path       string // path below the provider's root
	readOnly   bool
	fs         webdav.FileSystem
}

func (f *delegatingFs) getFsAndPath(ctx context.Context, op string, name string) (webdav.FileSystem, string, error) {
	res, err := f.resolveName(ctx, op, name)
	if err != nil {
		return nil, "", err
	}
	return res.fs, res.path, nil
}

func (f *delegatingFs) resolveName(ctx context.Context, op string, name string) (resolvedName, error) {
	mode, providerId, path := getModeAndProviderAndPath(name)
	f.log.Debug("delegating "+op, "mode", mode, "providerId", providerId, "path", path)

	switch mode {

	// "path" mode
	case "p":
		if providerId == "" {
			spacesFs, err := f.getSpacesFs(ctx)
			if err != nil {
				return resolvedName{}, err
			}
			return resolvedName{virtual: true, path: path, fs: spacesFs}, nil
		}

		resolvedProviderId, resolvedPath, readOnly, err := f.resolveSpace(ctx, providerId, path)
		if err != nil {
			return resolvedName{}, err
		}
		if resolvedProviderId == "" {
			return resolvedName{}, fs.ErrNotExist
		}

		f.log.Debug(fmt.Sprintf("resolved %s:%s to %s:%s", providerId, path, resolvedProviderId, resolvedPath), "providerId", providerId, "path", path, "resolvedProviderId", resolvedProviderId, "resolvedPath", resolvedPath)

		return resolvedName{
			providerId: resolvedProviderId,
			path:       resolvedPath,
			readOnly:   readOnly,
			fs:         f.providerFs(resolvedProviderId, readOnly),
		}, nil

	// "share mode"
	case "s":
		resolveRes, err := f.resolveShareResponse(ctx, providerId, path)
		if err != nil {
			return resolvedName{}, err
		}

		if resolveRes.ProviderId == "" {
			if len(resolveRes.Entries) == 0 {
				// an unknown share, or a share whose root has no reachable entry
				return resolvedName{}, fs.ErrNotExist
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
					return resolvedName{}, err
				}
				cache.setRoot(providerId, rootFs)
			}
			f.log.Debug("serving virtual share root", "shareId", providerId, "entries", len(rootFs.entries))
			return resolvedName{virtual: true, path: providerId, fs: rootFs}, nil
		}

		f.log.Debug(fmt.Sprintf("resolved %s:%s to %s:%s", providerId, path, resolveRes.ProviderId, resolveRes.Path), "providerId", providerId, "path", path, "resolvedProviderId", resolveRes.ProviderId, "resolvedPath", resolveRes.Path)

		return resolvedName{
			providerId: resolveRes.ProviderId,
			path:       resolveRes.Path,
			readOnly:   resolveRes.ReadOnly,
			fs:         f.providerFs(resolveRes.ProviderId, resolveRes.ReadOnly),
		}, nil

	// invalid mode
	default:
		return resolvedName{}, fs.ErrNotExist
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

	return res.ProviderId, spaces.ResolvePath(res.Path, filePath), res.ReadOnly, nil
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
