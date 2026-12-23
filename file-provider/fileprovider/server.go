// Copyright © 2024 Benjamin Schmitz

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

package fileprovider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/hamba/avro/v2"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/fx"
	"golang.org/x/net/webdav"
	"umbasa.net/seraph/events"
	"umbasa.net/seraph/logging"
	"umbasa.net/seraph/messaging"
	"umbasa.net/seraph/tracing"
)

type FileProviderServer struct {
	providerId string
	readOnly   bool

	log    *slog.Logger
	tracer trace.Tracer
	nc     *nats.Conn
	msgApi avro.API
	fs     webdav.FileSystem

	mu          sync.Mutex
	requestSub  *nats.Subscription
	requestChan chan *nats.Msg
	wg          sync.WaitGroup
	ctx         context.Context
	cancel      context.CancelFunc
}

type ServerParams struct {
	fx.In

	Nc      *nats.Conn
	Js      jetstream.JetStream
	Logger  *logging.Logger
	Tracing *tracing.Tracing
}

func toIoError(err error) IoError {
	if err == nil {
		return IoError{}
	}
	if errors.Is(err, io.EOF) {
		return IoError{err.Error(), "EOF"}
	}
	if errors.Is(err, fs.ErrInvalid) {
		return IoError{err.Error(), "ErrInvalid"}
	}
	if errors.Is(err, fs.ErrPermission) {
		return IoError{err.Error(), "ErrPermission"}
	}
	if errors.Is(err, fs.ErrExist) {
		return IoError{err.Error(), "ErrExist"}
	}
	if errors.Is(err, fs.ErrNotExist) {
		return IoError{err.Error(), "ErrNotExist"}
	}
	// Some providers (and os.Mkdir on a missing parent before the PathError
	// unwrap was made to satisfy fs.ErrNotExist on every Go version) return an
	// error that os.IsNotExist recognises but errors.Is(err, fs.ErrNotExist)
	// does not - notably a bare syscall.ENOENT not wrapped in an *os.PathError,
	// or a provider-specific error type whose Is-targeting predates the
	// io/fs sentinel. Mapping those to the same "ErrNotExist" class is what
	// keeps webdav_client's mkdirAll (which keys its segment walk off the 409
	// the gateway returns for ErrNotExist) working across every provider.
	if os.IsNotExist(err) {
		return IoError{err.Error(), "ErrNotExist"}
	}
	if errors.Is(err, fs.ErrClosed) {
		return IoError{err.Error(), "ErrClosed"}
	}
	return IoError{Error: err.Error()}
}

func NewFileProviderServer(p ServerParams, providerId string, fileSystem webdav.FileSystem, readOnly bool) (*FileProviderServer, error) {
	log := p.Logger.GetLogger("fileprovider." + providerId)
	msgApi := NewMessageApi()
	tracer := p.Tracing.TracerProvider.Tracer("fileprovider." + providerId)

	if p.Js != nil {
		cfg := jetstream.StreamConfig{
			Name:     events.FileInfoStream,
			Subjects: []string{events.FileProviderFileInfoTopic, events.FileProviderFileRemovedTopic},
		}

		_, err := p.Js.CreateOrUpdateStream(context.Background(), cfg)
		if err != nil {
			return nil, fmt.Errorf("Error while creating file info stream: %w", err)
		}
	}

	return &FileProviderServer{
		providerId: providerId,
		readOnly:   readOnly,
		log:        log,
		tracer:     tracer,
		nc:         p.Nc,
		msgApi:     msgApi,
		fs:         fileSystem,
	}, nil
}

func (s *FileProviderServer) Start() (err error) {
	providerTopic := FileProviderTopicPrefix + s.providerId
	requestChan := make(chan *nats.Msg, nats.DefaultSubPendingMsgsLimit)
	requestSub, err := s.nc.ChanQueueSubscribe(providerTopic, providerTopic, requestChan)
	ctx, cancel := context.WithCancel(context.Background())

	s.mu.Lock()
	s.requestChan = requestChan
	s.requestSub = requestSub
	s.ctx = ctx
	s.cancel = cancel
	s.mu.Unlock()

	s.wg.Add(1)
	go s.messageLoop(ctx, requestChan)
	return
}

func (s *FileProviderServer) Stop(force bool) (err error) {
	s.mu.Lock()
	cancel := s.cancel
	requestSub := s.requestSub
	requestChan := s.requestChan
	s.cancel = nil
	s.ctx = nil
	s.requestSub = nil
	s.requestChan = nil
	s.mu.Unlock()

	cancelFunc := func() {
		if cancel != nil {
			cancel()
		}
	}

	// if force is true then cancel the context to force-close any open files
	if force {
		cancelFunc()
	} else {
		defer cancelFunc()
	}

	if requestSub != nil {
		err = requestSub.Unsubscribe()
	}
	if requestChan != nil {
		close(requestChan)
	}

	s.wg.Wait()

	return
}

func (s *FileProviderServer) messageLoop(ctx context.Context, requestChan chan *nats.Msg) {
	defer s.wg.Done()

	for {
		msg, ok := <-requestChan
		if !ok {
			return
		}
		s.wg.Add(1)
		go s.handleMessage(ctx, msg)
	}
}

func (s *FileProviderServer) handleMessage(ctx context.Context, msg *nats.Msg) {
	defer s.wg.Done()

	ctx = messaging.ExtractTraceContext(ctx, msg)
	request := FileProviderRequest{}
	s.msgApi.Unmarshal(FileProviderRequestSchema, msg.Data, &request)

	response := s.handleRequest(ctx, &request)
	data, _ := s.msgApi.Marshal(FileProviderResponseSchema, response)
	msg.Respond(data)
}

func (s *FileProviderServer) handleRequest(ctx context.Context, request *FileProviderRequest) *FileProviderResponse {
	switch req := request.Request.(type) {
	case MkdirRequest:
		return s.handleMkdir(ctx, request.Uid, &req)
	case OpenFileRequest:
		return s.handleOpenFile(ctx, request.Uid, &req)
	case RemoveAllRequest:
		return s.handleRemoveALl(ctx, request.Uid, &req)
	case RenameRequest:
		return s.handleRename(ctx, request.Uid, &req)
	case RenameNoReplaceRequest:
		return s.handleRenameNoReplace(ctx, request.Uid, &req)
	case StatRequest:
		return s.handleStat(ctx, request.Uid, &req)
	default:
		return &FileProviderResponse{}
	}
}

func (s *FileProviderServer) handleMkdir(ctx context.Context, uid string, req *MkdirRequest) *FileProviderResponse {
	var span trace.Span
	ctx, span = s.tracer.Start(ctx, "mkdir")
	defer span.End()

	if s.readOnly {
		return &FileProviderResponse{
			Uid: uid,
			Response: MkdirResponse{
				Error: IoError{"read only", "ErrPermission"},
			},
		}
	}

	err := s.fs.Mkdir(ctx, req.Name, req.Perm)
	if err == nil {
		s.log.Debug("mkdir", "uid", uid, "req", req)
		// A new directory is a new entry the file-indexer should know about
		// (a PROPFIND on the parent, a backfill walking the tree, a gallery
		// rescan's walkDir - all discover it via Stat/Readdir, but a freshly
		// created dir would otherwise stay invisible until someone happens to
		// list its parent). Publish a FileInfoEvent so the indexer upserts it
		// immediately, the same way a Stat of an existing dir would.
		if fi, statErr := s.fs.Stat(ctx, req.Name); statErr == nil {
			if pubErr := s.publishFileInfoEvent(ctx, req.Name, fi, nil); pubErr != nil {
				s.log.Error("failed to publish file info event after mkdir", "uid", uid, "req", req, "error", pubErr)
			}
		}
	} else {
		s.log.Debug("mkdir failed", "uid", uid, "req", req, "error", err)
	}

	return &FileProviderResponse{
		Uid: uid,
		Response: MkdirResponse{
			Error: toIoError(err),
		},
	}
}

func (s *FileProviderServer) handleOpenFile(ctx context.Context, uid string, req *OpenFileRequest) *FileProviderResponse {
	var span trace.Span
	_, span = s.tracer.Start(ctx, "open")
	defer span.End()

	flag := req.Flag
	if s.readOnly {
		flag = os.O_RDONLY
	}
	file, err := s.fs.OpenFile(ctx, req.Name, flag, req.Perm)
	if err == nil {
		s.log.Debug("openFile", "uid", uid, "req", req)
	} else {
		s.log.Debug("openFile failed", "uid", uid, "req", req, "error", err)
	}

	response := OpenFileResponse{}
	if err == nil {
		fileId := uuid.New()
		err = newServerFile(ctx, uid, fileId, req.Name, file, s, flag)
		if err == nil {
			response.FileId = fileId.String()
		} else {
			response.Error = toIoError(err)
		}
	} else {
		response.Error = toIoError(err)
	}

	return &FileProviderResponse{
		Uid:      uid,
		Response: response,
	}
}

func (s *FileProviderServer) handleRemoveALl(ctx context.Context, uid string, req *RemoveAllRequest) *FileProviderResponse {
	var span trace.Span
	ctx, span = s.tracer.Start(ctx, "removeAll")
	defer span.End()

	if s.readOnly {
		return &FileProviderResponse{
			Uid: uid,
			Response: RemoveAllResponse{
				Error: IoError{"read only", "ErrPermission"},
			},
		}
	}

	err := s.fs.RemoveAll(ctx, req.Name)
	if err == nil {
		s.log.Debug("removeAll", "uid", uid, "req", req)
		if pubErr := s.publishFileRemovedEvent(ctx, req.Name); pubErr != nil {
			s.log.Error("failed to publish file removed event", "uid", uid, "req", req, "error", pubErr)
		}
	} else {
		s.log.Debug("removeAll failed", "uid", uid, "req", req, "error", err)
	}

	return &FileProviderResponse{
		Uid: uid,
		Response: RemoveAllResponse{
			Error: toIoError(err),
		},
	}
}

func (s *FileProviderServer) handleRename(ctx context.Context, uid string, req *RenameRequest) *FileProviderResponse {
	var span trace.Span
	ctx, span = s.tracer.Start(ctx, "rename")
	defer span.End()

	if s.readOnly {
		return &FileProviderResponse{
			Uid: uid,
			Response: RenameResponse{
				Error: IoError{"read only", "ErrPermission"},
			},
		}
	}

	err := s.fs.Rename(ctx, req.OldName, req.NewName)
	if err == nil {
		s.log.Debug("rename", "uid", uid, "req", req)
		if pubErr := s.publishFileRemovedEvent(ctx, req.OldName); pubErr != nil {
			s.log.Error("failed to publish file removed event", "uid", uid, "req", req, "error", pubErr)
		}
		// The target is now a new or changed file (the staging->target
		// rename of an atomic PUT, or a user-initiated MOVE). Without a
		// FileInfoEvent for NewName the file-indexer never sees it, no
		// FileChangedEvent is published, and the gallery never ingests -
		// exactly the "uploads don't appear until manual rescan" bug. Stat
		// the new path and publish, the same way handleStat does for an
		// explicit Stat.
		if fi, statErr := s.fs.Stat(ctx, req.NewName); statErr == nil {
			if pubErr := s.publishFileInfoEvent(ctx, req.NewName, fi, nil); pubErr != nil {
				s.log.Error("failed to publish file info event after rename", "uid", uid, "req", req, "error", pubErr)
			}
		}
	} else {
		s.log.Debug("rename failed", "uid", uid, "req", req, "error", err)
	}

	return &FileProviderResponse{
		Uid: uid,
		Response: RenameResponse{
			Error: toIoError(err),
		},
	}
}

func (s *FileProviderServer) handleRenameNoReplace(ctx context.Context, uid string, req *RenameNoReplaceRequest) *FileProviderResponse {
	var span trace.Span
	ctx, span = s.tracer.Start(ctx, "renameNoReplace")
	defer span.End()

	if s.readOnly {
		return &FileProviderResponse{
			Uid: uid,
			Response: RenameNoReplaceResponse{
				Error: IoError{"read only", "ErrPermission"},
			},
		}
	}

	err := RenameNoReplace(ctx, s.fs, req.OldName, req.NewName)
	if err == nil {
		s.log.Debug("create-only rename", "uid", uid, "req", req)
		if pubErr := s.publishFileRemovedEvent(ctx, req.OldName); pubErr != nil {
			s.log.Error("failed to publish file removed event", "uid", uid, "path", req.OldName, "error", pubErr)
		}
		if fi, statErr := s.fs.Stat(ctx, req.NewName); statErr == nil {
			if pubErr := s.publishFileInfoEvent(ctx, req.NewName, fi, nil); pubErr != nil {
				s.log.Error("failed to publish file info event after create-only rename", "uid", uid, "path", req.NewName, "error", pubErr)
			}
		}
	} else {
		s.log.Debug("create-only rename failed", "uid", uid, "req", req, "error", err)
	}

	return &FileProviderResponse{
		Uid: uid,
		Response: RenameNoReplaceResponse{
			Error: toIoError(err),
		},
	}
}

func (s *FileProviderServer) handleStat(ctx context.Context, uid string, req *StatRequest) *FileProviderResponse {
	var span trace.Span
	ctx, span = s.tracer.Start(ctx, "stat")
	defer span.End()

	fileInfo, err := s.fs.Stat(ctx, req.Name)
	if err == nil {
		s.log.Debug("fileInfo", "uid", uid, "req", req)
	} else {
		s.log.Debug("fileInfo failed", "uid", uid, "req", req, "error", err)
	}

	response := FileInfoResponse{}
	if err == nil {
		response.Name = fileInfo.Name()
		response.IsDir = fileInfo.IsDir()
		response.Size = fileInfo.Size()
		response.Mode = fileInfo.Mode()
		response.ModTime = fileInfo.ModTime().Unix()

		s.publishFileInfoEvent(ctx, req.Name, fileInfo, nil)
	} else {
		response.Error = toIoError(err)
	}

	return &FileProviderResponse{
		Uid:      uid,
		Response: response,
	}
}

func (s *FileProviderServer) publishFileInfoEvent(ctx context.Context, path string, fileInfo os.FileInfo, readdir *events.ReadDir) error {
	fileInfoEvent := events.FileInfoEvent{
		Event: events.Event{
			ID:      uuid.NewString(),
			Version: 1,
		},
		Readdir:    readdir,
		ProviderID: s.providerId,
		Path:       ensureAbsolutePath(path),
		IsDir:      fileInfo.IsDir(),
		Size:       fileInfo.Size(),
		Mode:       int64(fileInfo.Mode()),
		ModTime:    fileInfo.ModTime().Unix(),
	}
	fileInfoEventData, _ := fileInfoEvent.Marshal()
	return s.nc.Publish(fmt.Sprintf(events.FileProviderFileInfoTopicPattern, s.providerId), fileInfoEventData)
}

func (s *FileProviderServer) publishFileRemovedEvent(ctx context.Context, path string) error {
	ev := events.FileRemovedEvent{
		Event: events.Event{
			ID:      uuid.NewString(),
			Version: 1,
		},
		ProviderID: s.providerId,
		Path:       ensureAbsolutePath(path),
	}
	data, err := ev.Marshal()
	if err != nil {
		return fmt.Errorf("error while marshalling FileRemovedEvent: %w", err)
	}
	return s.nc.Publish(fmt.Sprintf(events.FileProviderFileRemovedTopicPattern, s.providerId), data)
}

func ensureAbsolutePath(p string) string {
	if !strings.HasPrefix(p, "/") {
		return "/" + p
	}
	return p
}
