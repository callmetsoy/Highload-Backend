package grpcsvc

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"sis2/gen"
	"sis2/internal/domain"
)

type Server struct {
	gen.UnimplementedUrlServiceServer
	svc *domain.UrlService
}

func NewServer(svc *domain.UrlService) *Server {
	return &Server{svc: svc}
}

func (s *Server) CreateShortUrl(ctx context.Context, req *gen.CreateUrlRequest) (*gen.CreateUrlResponse, error) {
	if req.LongUrl == "" {
		return nil, status.Error(codes.InvalidArgument, "long_url is required")
	}

	res, err := s.svc.Create(ctx, domain.CreateUrlInput{
		LongURL:        req.LongUrl,
		CustomAlias:    req.CustomAlias,
		IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		if errors.Is(err, domain.ErrInvalidAlias) || errors.Is(err, domain.ErrInvalidURL) {
			return nil, status.Errorf(codes.InvalidArgument, "create: %v", err)
		}
		if errors.Is(err, domain.ErrAliasTaken) || errors.Is(err, domain.ErrIdempotencyConflict) {
			return nil, status.Errorf(codes.AlreadyExists, "create: %v", err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, status.Error(codes.DeadlineExceeded, "create deadline exceeded")
		}
		if errors.Is(err, context.Canceled) {
			return nil, status.Error(codes.Canceled, "create cancelled")
		}
		return nil, status.Errorf(codes.Internal, "create: %v", err)
	}

	return &gen.CreateUrlResponse{
		ShortUrl:  res.ShortURL,
		ShortCode: res.ShortCode,
	}, nil
}
