package conversion

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"sync"
	"time"

	api "github.com/topazape/dojou/api/imev1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

type Engine interface {
	Open(context.Context) (Session, error)
}

type Session interface {
	Apply(context.Context, *api.ApplyRequest, bool) (*api.ApplyResponse, error)
	Close(context.Context) error
}

type Server struct {
	api.UnimplementedInputMethodServer
	engine         Engine
	liveConversion bool
	mu             sync.Mutex
	id             uint64
	session        Session
	revision       uint64
}

func NewServer(engine Engine, liveConversion bool) *Server {
	return &Server{engine: engine, liveConversion: liveConversion}
}

func (s *Server) Open(ctx context.Context, _ *emptypb.Empty) (*api.InputContext, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	// Open supersedes any context left behind by a disconnected client.
	s.close()
	session, err := s.engine.Open(ctx)
	if err != nil {
		return nil, err
	}
	s.session = session
	if err := ctx.Err(); err != nil {
		s.close()
		return nil, status.FromContextError(err).Err()
	}
	var token [8]byte
	for {
		rand.Read(token[:])
		id := binary.LittleEndian.Uint64(token[:])
		if id != 0 && id != s.id {
			s.id = id
			break
		}
	}
	s.revision = 0
	return &api.InputContext{Id: s.id}, nil
}

func (s *Server) Apply(ctx context.Context, req *api.ApplyRequest) (*api.ApplyResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	if s.session == nil || req.ContextId != s.id {
		return nil, status.Error(codes.FailedPrecondition, "inactive input context")
	}
	if req.Input == nil {
		return nil, status.Error(codes.InvalidArgument, "input is required")
	}
	if candidate := req.GetAcceptCandidate(); candidate != nil && candidate.Revision != s.revision {
		return nil, status.Error(codes.FailedPrecondition, "stale candidate revision")
	}
	response, err := s.session.Apply(ctx, req, s.liveConversion)
	if err != nil {
		switch status.Code(err) {
		case codes.InvalidArgument, codes.FailedPrecondition:
		default:
			s.close()
		}
		return nil, err
	}
	s.revision++
	response.Display.Revision = s.revision
	return response, nil
}

func (s *Server) Close(_ context.Context, req *api.InputContext) (*emptypb.Empty, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.session != nil && req.Id == s.id {
		s.close()
	}
	return &emptypb.Empty{}, nil
}

func (s *Server) close() {
	if s.session == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_ = s.session.Close(ctx)
	s.session = nil
}
