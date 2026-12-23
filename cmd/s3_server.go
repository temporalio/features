package cmd

import (
	"net"
	"net/http"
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
	server http.Server
	env    []string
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

	srv := &s3Server{env: []string{
		s3BucketEnv + "=" + s3Bucket,
		s3EndpointEnv + "=http://" + l.Addr().String(),
		"AWS_ACCESS_KEY_ID=features",
		"AWS_SECRET_ACCESS_KEY=features",
		"AWS_REGION=us-east-1",
	}}
	srv.server.Handler = gofakes3.New(backend).Server()
	go func() {
		if err := srv.server.Serve(l); err != http.ErrServerClosed {
			logger.Error("S3 server failed", "error", err)
		}
	}()
	return srv, nil
}

func (s *s3Server) Close() error {
	return s.server.Close()
}
