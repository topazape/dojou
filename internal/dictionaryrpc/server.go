package dictionaryrpc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/topazape/dojou/api/dictionaryv1"
	"github.com/topazape/dojou/internal/dictionary"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/types/known/emptypb"
)

type server struct {
	dictionaryv1.UnimplementedDictionaryServer
	lifecycle context.Context
	store     dictionary.Store
	profile   string
	mozcCall  func(context.Context, []byte) ([]byte, error)
}

func Register(lifecycle context.Context, registrar grpc.ServiceRegistrar, store dictionary.Store, profile string, mozcCall func(context.Context, []byte) ([]byte, error)) {
	dictionaryv1.RegisterDictionaryServer(registrar, &server{lifecycle: lifecycle, store: store, profile: profile, mozcCall: mozcCall})
}

func (s *server) withStore(ctx context.Context, operation func() error) (*emptypb.Empty, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	unlock, err := s.store.Lock()
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	defer unlock()
	if err := operation(); err != nil {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		if errors.Is(err, os.ErrNotExist) {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	return &emptypb.Empty{}, nil
}

func (s *server) AddLocal(stream dictionaryv1.Dictionary_AddLocalServer) error {
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	stop := context.AfterFunc(s.lifecycle, cancel)
	defer stop()

	// Recv unblocks when the handler returns and gRPC cancels the stream.
	type received struct {
		part *dictionaryv1.AddLocalRequest
		err  error
	}
	parts := make(chan received)
	go func() {
		for ctx.Err() == nil {
			part, err := stream.Recv()
			select {
			case parts <- received{part, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	recv := func() (*dictionaryv1.AddLocalRequest, error) {
		select {
		case result := <-parts:
			return result.part, result.err
		case <-ctx.Done():
			return nil, status.FromContextError(ctx.Err()).Err()
		}
	}
	first, err := recv()
	if errors.Is(err, io.EOF) {
		return status.Error(codes.InvalidArgument, "missing dictionary name")
	}
	if err != nil {
		return err
	}
	name := first.GetName()
	if name == "" {
		return status.Error(codes.InvalidArgument, "send the dictionary name first")
	}
	file, err := os.CreateTemp("", "dojou-upload-*.tsv")
	if err != nil {
		return status.Error(codes.Internal, "create dictionary upload")
	}
	defer os.Remove(file.Name())
	defer file.Close()
	var size int64
	for {
		part, err := recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		chunk, ok := part.GetPart().(*dictionaryv1.AddLocalRequest_Tsv)
		if !ok {
			return status.Error(codes.InvalidArgument, "expected TSV bytes after the dictionary name")
		}
		size += int64(len(chunk.Tsv))
		if size > dictionary.MaxTSVBytes {
			return status.Error(codes.ResourceExhausted, "dictionary exceeds 512 MiB")
		}
		if _, err := file.Write(chunk.Tsv); err != nil {
			return status.Error(codes.Internal, "write dictionary upload")
		}
	}
	if err := file.Close(); err != nil {
		return status.Error(codes.Internal, "close dictionary upload")
	}
	response, err := s.withStore(ctx, func() error { return s.store.Add(name, file.Name()) })
	if err != nil {
		return err
	}
	return stream.SendAndClose(response)
}

func (s *server) runGit(ctx context.Context, operation func(context.Context) error) (*emptypb.Empty, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	stop := context.AfterFunc(s.lifecycle, cancel)
	defer stop()
	if err := operation(ctx); err != nil {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	return &emptypb.Empty{}, nil
}

func (s *server) AddGit(ctx context.Context, req *dictionaryv1.AddGitRequest) (*emptypb.Empty, error) {
	if req.GetSource() == nil {
		return nil, status.Error(codes.InvalidArgument, "missing Git dictionary source")
	}
	source := req.GetSource()
	return s.runGit(ctx, func(ctx context.Context) error {
		return s.store.AddGit(ctx, req.GetName(), dictionary.GitSource{URL: source.GetUrl(), Ref: source.GetRef(), Path: source.GetPath()})
	})
}

func (s *server) List(ctx context.Context, _ *emptypb.Empty) (*dictionaryv1.ListResponse, error) {
	result := &dictionaryv1.ListResponse{Directory: string(s.store)}
	_, err := s.withStore(ctx, func() error {
		packages, err := s.store.Packages(s.profile)
		if err != nil {
			return err
		}
		for _, pkg := range packages {
			item := &dictionaryv1.Package{Name: pkg.Name, FetchedRevision: pkg.Revision, AppliedRevision: pkg.Applied}
			if pkg.Source != nil {
				item.Source = &dictionaryv1.GitSource{Url: pkg.Source.URL, Ref: pkg.Source.Ref, Path: pkg.Source.Path}
			}
			result.Packages = append(result.Packages, item)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *server) Update(ctx context.Context, req *dictionaryv1.PackageName) (*emptypb.Empty, error) {
	return s.runGit(ctx, func(ctx context.Context) error {
		return s.store.UpdateGit(ctx, req.GetName())
	})
}

func (s *server) Remove(ctx context.Context, req *dictionaryv1.PackageName) (*emptypb.Empty, error) {
	return s.withStore(ctx, func() error { return s.store.Remove(req.GetName()) })
}

func (s *server) Sync(ctx context.Context, _ *emptypb.Empty) (*emptypb.Empty, error) {
	return s.withStore(ctx, func() error {
		return s.store.Sync(s.profile, func(entries []dictionary.Entry) error {
			// Finish the reload or rollback even when the client disconnects.
			return dictionary.SyncMozc(s.profile, entries, func() error {
				return s.reloadMozc(context.WithoutCancel(ctx))
			})
		})
	})
}

func (s *server) reloadMozc(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// commands.Input.type = RELOAD_AND_WAIT (15).
	request := protowire.AppendVarint(protowire.AppendTag(nil, 1, protowire.VarintType), 15)
	data, err := s.mozcCall(ctx, request)
	if err != nil {
		return fmt.Errorf("reload Mozc dictionary: %w", err)
	}
	hasID := false
	for len(data) != 0 {
		tag, kind, n := protowire.ConsumeField(data)
		if n < 0 {
			return fmt.Errorf("decode Mozc reload response: %w", protowire.ParseError(n))
		}
		if kind == protowire.VarintType {
			switch tag {
			case 1: // commands.Output.id is set for sessionless responses.
				hasID = true
			case 11: // commands.Output.error_code
				_, _, header := protowire.ConsumeTag(data[:n])
				if code, _ := protowire.ConsumeVarint(data[header:n]); code != 0 {
					return fmt.Errorf("Mozc rejected dictionary reload (code %d)", code)
				}
			}
		}
		data = data[n:]
	}
	if !hasID {
		return errors.New("invalid Mozc reload response: missing session ID")
	}
	return nil
}
