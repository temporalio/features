package cmd

import (
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
	"go.temporal.io/sdk/log"
)

const (
	externalStorageFeaturePrefix = "external_storage/"
	s3BucketEnv                  = "TEMPORAL_FEATURES_S3_BUCKET"
	s3EndpointEnv                = "TEMPORAL_FEATURES_S3_ENDPOINT"
	s3Bucket                     = "temporal-features"
)

type s3Server struct {
	server   http.Server
	previous map[string]*string
}

func batchNeedsS3(batch runBatch) bool {
	for _, feature := range batch.Run.Features {
		if strings.HasPrefix(feature.Dir, externalStorageFeaturePrefix) {
			return true
		}
	}
	return false
}

func startS3Server(logger log.Logger) (*s3Server, error) {
	backend := s3mem.New()
	if err := backend.CreateBucket(s3Bucket); err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp", "127.0.0.1:")
	if err != nil {
		return nil, err
	}

	srv := &s3Server{previous: map[string]*string{}}
	srv.server.Handler = gofakes3.New(backend).Server()
	go func() {
		if err := srv.server.Serve(l); err != http.ErrServerClosed {
			logger.Error("S3 server failed", "error", err)
		}
	}()

	srv.setEnv(s3BucketEnv, s3Bucket)
	srv.setEnv(s3EndpointEnv, "http://"+l.Addr().String())
	srv.setEnv("AWS_ACCESS_KEY_ID", "features")
	srv.setEnv("AWS_SECRET_ACCESS_KEY", "features")
	srv.setEnv("AWS_REGION", "us-east-1")
	return srv, nil
}

func (s *s3Server) setEnv(name, value string) {
	if previous, ok := os.LookupEnv(name); ok {
		s.previous[name] = &previous
	} else {
		s.previous[name] = nil
	}
	_ = os.Setenv(name, value)
}

func (s *s3Server) Close() error {
	for name, previous := range s.previous {
		if previous == nil {
			_ = os.Unsetenv(name)
		} else {
			_ = os.Setenv(name, *previous)
		}
	}
	return s.server.Close()
}
