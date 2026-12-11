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
	"runtime/debug"
	"strings"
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
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	bucket               = "temporal-features"
	driverName           = "aws.s3driver"
	referenceType        = "temporal.api.sdk.v1.ExternalStorageReference"
	workflowID           = "s3-interop"
	foreignSignal        = "foreign"
	doneSignal           = "done"
	payloadSizeThreshold = 1024
	namespacePlaceholder = "namespace"
	recordEnv            = "TEMPORAL_FEATURES_S3_INTEROP_RECORD"
	recordPrefix         = "go."
)

var (
	value = strings.Repeat("x", 2*payloadSizeThreshold)
	store = newFileClient()
)

var Feature = harness.Feature{
	Workflows:     Workflow,
	Execute:       execute,
	CheckResult:   checkResult,
	CheckHistory:  checkHistory,
	ClientOptions: client.Options{ExternalStorage: externalStorage()},
}

func Workflow(ctx workflow.Context, input string) (string, error) {
	var expected int
	workflow.GetSignalChannel(ctx, doneSignal).Receive(ctx, &expected)

	foreign := workflow.GetSignalChannel(ctx, foreignSignal)
	received := 0
	var payload string
	for foreign.ReceiveAsync(&payload) {
		if payload != input {
			return "", fmt.Errorf("foreign payload %d differs from the input", received)
		}
		received++
	}
	if received != expected {
		return "", fmt.Errorf("received %d foreign payloads, expected %d", received, expected)
	}
	return input, nil
}

func execute(ctx context.Context, r *harness.Runner) (client.WorkflowRun, error) {
	records, err := loadRecords(r, "")
	if err != nil {
		return nil, err
	}
	references := make([]*commonpb.Payload, 0, len(records))
	for name, rec := range records {
		relocated := rec.relocate(name)
		reference, err := relocated.parseReference()
		if err != nil {
			return nil, err
		}
		if err := store.PutObject(ctx, reference.ClaimData["bucket"], reference.ClaimData["key"], rec.Object); err != nil {
			return nil, err
		}
		references = append(references, relocated.Reference)
	}

	run, err := r.Client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:                       workflowID,
		TaskQueue:                r.TaskQueue,
		WorkflowExecutionTimeout: time.Minute,
	}, Workflow, value)
	if err != nil {
		return nil, err
	}

	for _, reference := range references {
		_, err = r.Client.WorkflowService().SignalWorkflowExecution(ctx, &workflowservice.SignalWorkflowExecutionRequest{
			Namespace:         r.Namespace,
			WorkflowExecution: &commonpb.WorkflowExecution{WorkflowId: run.GetID(), RunId: run.GetRunID()},
			SignalName:        foreignSignal,
			Input:             &commonpb.Payloads{Payloads: []*commonpb.Payload{reference}},
		})
		if err != nil {
			return nil, err
		}
	}
	return run, r.Client.SignalWorkflow(ctx, run.GetID(), run.GetRunID(), doneSignal, len(records))
}

func checkResult(ctx context.Context, r *harness.Runner, run client.WorkflowRun) error {
	var result string
	if err := run.Get(ctx, &result); err != nil {
		return err
	}
	r.Require.Equal(value, result)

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

	prefix := "v0/ns/" + r.Namespace + "/wt/" + started.GetWorkflowType().GetName() + "/wi/" + workflowID
	input := started.GetInput().GetPayloads()[0]
	object := checkReference(ctx, r, input, prefix+"/ri/null/d/sha256/")
	checkReference(ctx, r, completed.GetResult().GetPayloads()[0], prefix+"/ri/"+run.GetRunID()+"/d/sha256/")

	current := newRecord(r, input, object)
	if os.Getenv(recordEnv) != "" {
		return current.save(r)
	}
	recorded, err := loadRecords(r, recordPrefix)
	if err != nil {
		return err
	}
	currentReference, err := current.parseReference()
	if err != nil {
		return err
	}
	for name, rec := range recorded {
		reference, err := rec.parseReference()
		if err != nil {
			return err
		}
		r.Require.Equal(rec.Reference.GetMetadata(), current.Reference.GetMetadata(), "metadata differs from %s", name)
		r.Require.Equal(reference, currentReference, "reference differs from %s", name)
		r.Require.True(proto.Equal(
			&commonpb.Payload{ExternalPayloads: rec.Reference.GetExternalPayloads()},
			&commonpb.Payload{ExternalPayloads: current.Reference.GetExternalPayloads()},
		), "external payloads differ from %s", name)
		r.Require.Equal(rec.Object, current.Object, "object differs from %s", name)
	}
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

func checkReference(ctx context.Context, r *harness.Runner, payload *commonpb.Payload, keyPrefix string) []byte {
	r.Require.Equal("json/protobuf", string(payload.GetMetadata()["encoding"]))
	r.Require.Equal(referenceType, string(payload.GetMetadata()["messageType"]))

	var reference storageReference
	r.Require.NoError(json.Unmarshal(payload.GetData(), &reference))
	r.Require.Equal(driverName, reference.DriverName)
	r.Require.Equal(bucket, reference.ClaimData["bucket"])
	r.Require.Equal("sha256", reference.ClaimData["hash_algorithm"])
	r.Require.Equal(keyPrefix+reference.ClaimData["hash_value"], reference.ClaimData["key"])

	object, err := store.GetObject(ctx, bucket, reference.ClaimData["key"])
	r.Require.NoError(err)
	digest := sha256.Sum256(object)
	r.Require.Equal(reference.ClaimData["hash_value"], hex.EncodeToString(digest[:]))

	stored := &commonpb.Payload{}
	r.Require.NoError(proto.Unmarshal(object, stored))
	var decoded string
	r.Require.NoError(converter.GetDefaultDataConverter().FromPayload(stored, &decoded))
	r.Require.Equal(value, decoded)
	return object
}

type record struct {
	Reference *commonpb.Payload
	Object    []byte
}

type recordFile struct {
	Reference json.RawMessage `json:"reference"`
	Object    string          `json:"object"`
}

func newRecord(r *harness.Runner, reference *commonpb.Payload, object []byte) record {
	scrubbed := proto.Clone(reference).(*commonpb.Payload)
	scrubbed.Data = []byte(strings.ReplaceAll(string(scrubbed.GetData()), r.Namespace, namespacePlaceholder))
	return record{Reference: scrubbed, Object: object}
}

func (rec record) relocate(name string) record {
	relocated := proto.Clone(rec.Reference).(*commonpb.Payload)
	namespace := "/ns/" + namespacePlaceholder + "/"
	relocated.Data = []byte(strings.ReplaceAll(string(relocated.GetData()), namespace, "/ns/"+strings.TrimSuffix(name, ".json")+"/"))
	return record{Reference: relocated, Object: rec.Object}
}

func (rec record) parseReference() (storageReference, error) {
	var reference storageReference
	err := json.Unmarshal(rec.Reference.GetData(), &reference)
	return reference, err
}

func (rec record) save(r *harness.Runner) error {
	reference, err := protojson.Marshal(rec.Reference)
	if err != nil {
		return err
	}
	content, err := json.MarshalIndent(recordFile{
		Reference: reference,
		Object:    base64.StdEncoding.EncodeToString(rec.Object),
	}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dataDir(r), recordPrefix+sdkVersion()+".json"), append(content, '\n'), 0o644)
}

func loadRecords(r *harness.Runner, prefix string) (map[string]record, error) {
	files, err := filepath.Glob(filepath.Join(dataDir(r), prefix+"*.json"))
	if err != nil {
		return nil, err
	}
	records := map[string]record{}
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		var stored recordFile
		if err := json.Unmarshal(content, &stored); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		reference := &commonpb.Payload{}
		if err := protojson.Unmarshal(stored.Reference, reference); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		object, err := base64.StdEncoding.DecodeString(stored.Object)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		records[filepath.Base(file)] = record{Reference: reference, Object: object}
	}
	return records, nil
}

func dataDir(r *harness.Runner) string {
	return filepath.Join(r.Feature.AbsDir, "data")
}

func sdkVersion() string {
	info, _ := debug.ReadBuildInfo()
	for _, dep := range info.Deps {
		if dep.Path == "go.temporal.io/sdk" {
			return strings.TrimPrefix(dep.Version, "v")
		}
	}
	return "unknown"
}

func externalStorage() converter.ExternalStorage {
	driver, err := s3driver.NewDriver(s3driver.Options{
		Client: store,
		Bucket: s3driver.StaticBucket(bucket),
	})
	if err != nil {
		panic(err)
	}
	return converter.ExternalStorage{
		Drivers:              []converter.StorageDriver{driver},
		PayloadSizeThreshold: payloadSizeThreshold,
	}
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
