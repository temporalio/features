package s3_interop

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/temporalio/features/harness/go/harness"
	commonpb "go.temporal.io/api/common/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/contrib/aws/s3driver"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

const (
	bucket          = "features"
	driverName      = "aws.s3driver"
	referenceType   = "temporal.api.sdk.v1.ExternalStorageReference"
	referenceMarker = "__temporal_external_storage_reference"
	signalName      = "foreign"
	foreignValue    = "hello"
	foreignPayload  = "ChYKCGVuY29kaW5nEgpqc29uL3BsYWluEgciaGVsbG8i"
	foreignHash     = "1b8435174847de88db3a8c5a764295d62add152743b3a9a730796a4c090caf8c"
	inputHash       = "8016abfa3587d601e521edf45b84c3fca4ef12f10d6b470d4c4aa0eab0f82f1a"
)

var (
	input = strings.Repeat("x", 300*1024)
	store = sync.OnceValue(newFileClient)
)

var Feature = harness.Feature{
	Workflows:     Workflow,
	Execute:       execute,
	CheckResult:   checkResult,
	CheckHistory:  checkHistory,
	ClientOptions: client.Options{ExternalStorage: externalStorage()},
}

func Workflow(ctx workflow.Context, value string) (string, error) {
	var foreign string
	workflow.GetSignalChannel(ctx, signalName).Receive(ctx, &foreign)
	if foreign != foreignValue {
		return "", fmt.Errorf("foreign payload is %q, expected %q", foreign, foreignValue)
	}
	return value, nil
}

func execute(ctx context.Context, r *harness.Runner) (client.WorkflowRun, error) {
	data, _ := base64.StdEncoding.DecodeString(foreignPayload)
	if err := store().PutObject(ctx, bucket, foreignKey(), data); err != nil {
		return nil, err
	}

	run, err := r.Client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		TaskQueue:                r.TaskQueue,
		WorkflowExecutionTimeout: time.Minute,
	}, Workflow, input)
	if err != nil {
		return nil, err
	}

	reference, err := json.Marshal(storageReference{DriverName: driverName, ClaimData: map[string]string{
		"bucket":         bucket,
		"key":            foreignKey(),
		"hash_algorithm": "sha256",
		"hash_value":     foreignHash,
	}})
	if err != nil {
		return nil, err
	}

	_, err = r.Client.WorkflowService().SignalWorkflowExecution(ctx, &workflowservice.SignalWorkflowExecutionRequest{
		Namespace:         r.Namespace,
		WorkflowExecution: &commonpb.WorkflowExecution{WorkflowId: run.GetID(), RunId: run.GetRunID()},
		SignalName:        signalName,
		Input: &commonpb.Payloads{Payloads: []*commonpb.Payload{{
			Metadata: map[string][]byte{
				"encoding":      []byte("json/protobuf"),
				"messageType":   []byte(referenceType),
				referenceMarker: []byte("true"),
			},
			Data: reference,
		}}},
	})
	return run, err
}

func checkResult(ctx context.Context, r *harness.Runner, run client.WorkflowRun) error {
	var result string
	if err := run.Get(ctx, &result); err != nil {
		return err
	}
	r.Require.Equal(input, result)

	response, err := r.Client.WorkflowService().GetWorkflowExecutionHistory(ctx, &workflowservice.GetWorkflowExecutionHistoryRequest{
		Namespace: r.Namespace,
		Execution: &commonpb.WorkflowExecution{WorkflowId: run.GetID(), RunId: run.GetRunID()},
	})
	if err != nil {
		return err
	}

	var started *historypb.WorkflowExecutionStartedEventAttributes
	var completed *historypb.WorkflowExecutionCompletedEventAttributes
	for _, event := range response.GetHistory().GetEvents() {
		if attrs := event.GetWorkflowExecutionStartedEventAttributes(); attrs != nil {
			started = attrs
		}
		if attrs := event.GetWorkflowExecutionCompletedEventAttributes(); attrs != nil {
			completed = attrs
		}
	}
	r.Require.NotNil(started)
	r.Require.NotNil(completed)

	prefix := "v0/ns/" + r.Namespace + "/wt/" + started.GetWorkflowType().GetName() + "/wi/" + run.GetID()
	inputKey := checkReference(r, started.GetInput().GetPayloads()[0], prefix+"/ri/null/d/sha256/"+inputHash)
	checkReference(r, completed.GetResult().GetPayloads()[0], prefix+"/ri/"+run.GetRunID()+"/d/sha256/"+inputHash)

	object, err := store().GetObject(ctx, bucket, inputKey)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(object)
	r.Require.Equal(inputHash, hex.EncodeToString(digest[:]))
	return nil
}

func checkHistory(ctx context.Context, r *harness.Runner, run client.WorkflowRun) error {
	replayer, err := worker.NewWorkflowReplayerWithOptions(worker.WorkflowReplayerOptions{ExternalStorage: externalStorage()})
	if err != nil {
		return err
	}
	replayer.RegisterWorkflow(Workflow)
	return replayer.ReplayWorkflowExecution(ctx, r.Client.WorkflowService(), nil, r.Namespace, workflow.Execution{
		ID:    run.GetID(),
		RunID: run.GetRunID(),
	})
}

type storageReference struct {
	DriverName string            `json:"driverName"`
	ClaimData  map[string]string `json:"claimData"`
}

func checkReference(r *harness.Runner, payload *commonpb.Payload, key string) string {
	r.Require.Equal("json/protobuf", string(payload.GetMetadata()["encoding"]))
	r.Require.Equal(referenceType, string(payload.GetMetadata()["messageType"]))

	var reference storageReference
	r.Require.NoError(json.Unmarshal(payload.GetData(), &reference))
	r.Require.Equal(storageReference{DriverName: driverName, ClaimData: map[string]string{
		"bucket":         bucket,
		"key":            key,
		"hash_algorithm": "sha256",
		"hash_value":     inputHash,
	}}, reference)
	return key
}

func foreignKey() string {
	return "v0/d/sha256/" + foreignHash
}

func externalStorage() converter.ExternalStorage {
	driver, err := s3driver.NewDriver(s3driver.Options{
		Client: lazyFileClient{},
		Bucket: s3driver.StaticBucket(bucket),
	})
	if err != nil {
		panic(err)
	}
	return converter.ExternalStorage{Drivers: []converter.StorageDriver{driver}}
}

type fileClient struct {
	root string
}

func newFileClient() fileClient {
	root, err := os.MkdirTemp("", "s3-interop-")
	if err != nil {
		panic(err)
	}
	return fileClient{root: root}
}

func (c fileClient) path(bucket, key string) string {
	return filepath.Join(c.root, bucket, filepath.FromSlash(key))
}

func (c fileClient) PutObject(_ context.Context, bucket, key string, data []byte) error {
	path := c.path(bucket, key)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func (c fileClient) ObjectExists(_ context.Context, bucket, key string) (bool, error) {
	_, err := os.Stat(c.path(bucket, key))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (c fileClient) GetObject(_ context.Context, bucket, key string) ([]byte, error) {
	return os.ReadFile(c.path(bucket, key))
}

type lazyFileClient struct{}

func (lazyFileClient) PutObject(ctx context.Context, bucket, key string, data []byte) error {
	return store().PutObject(ctx, bucket, key, data)
}

func (lazyFileClient) ObjectExists(ctx context.Context, bucket, key string) (bool, error) {
	return store().ObjectExists(ctx, bucket, key)
}

func (lazyFileClient) GetObject(ctx context.Context, bucket, key string) ([]byte, error) {
	return store().GetObject(ctx, bucket, key)
}
