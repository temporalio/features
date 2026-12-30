package standalone_cancel

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/temporalio/features/harness/go/harness"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

var Feature = harness.Feature{
	Workflows:  Workflow,
	Activities: HeartbeatUntilCanceled,
	Execute:    Execute,
}

func Workflow(workflow.Context) error { return nil }

func HeartbeatUntilCanceled(ctx context.Context) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		activity.RecordHeartbeat(ctx, "running")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func Execute(ctx context.Context, r *harness.Runner) (client.WorkflowRun, error) {
	// 1. Start the heartbeating standalone activity.
	handle, err := r.Client.ExecuteActivity(ctx, client.StartActivityOptions{
		ID:                  uuid.NewString(),
		TaskQueue:           r.TaskQueue,
		StartToCloseTimeout: time.Minute,
		HeartbeatTimeout:    5 * time.Second,
		RetryPolicy:         harness.RetryDisabled,
	}, HeartbeatUntilCanceled)
	r.Require.NoError(err)

	// 2. Wait for a recorded heartbeat from the running activity.
	readyCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		desc, err := handle.Describe(readyCtx, client.DescribeActivityOptions{})
		r.Require.NoError(err)
		if desc.Status == enums.ACTIVITY_EXECUTION_STATUS_RUNNING && desc.TotalHeartbeatCount > 0 {
			break
		}
		select {
		case <-readyCtx.Done():
			r.Require.FailNow("Activity did not record a heartbeat before the deadline")
		case <-ticker.C:
		}
	}

	// 3. Cancel the activity through its handle.
	r.Require.NoError(handle.Cancel(ctx, client.CancelActivityOptions{}))

	// 4. Assert the handle result fails with cancellation.
	err = handle.Get(ctx, nil)
	r.Require.True(temporal.IsCanceledError(err), "expected a cancellation error, got %v", err)

	// 5. Assert the terminal status is Canceled.
	desc, err := handle.Describe(ctx, client.DescribeActivityOptions{})
	r.Require.NoError(err)
	r.Require.Equal(enums.ACTIVITY_EXECUTION_STATUS_CANCELED, desc.Status)
	return nil, nil
}
