package overlap_skip

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/temporalio/features/harness/go/harness"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"
)

var Feature = harness.Feature{Workflows: Workflow, Execute: Execute}

func Workflow(ctx workflow.Context) error {
	workflow.GetSignalChannel(ctx, "unblock").Receive(ctx, nil)
	return nil
}

func Execute(ctx context.Context, r *harness.Runner) (client.WorkflowRun, error) {
	// 1. Create a paused SKIP schedule with a blocking workflow.
	handle, err := r.Client.ScheduleClient().Create(ctx, client.ScheduleOptions{
		ID:   uuid.NewString(),
		Spec: client.ScheduleSpec{Intervals: []client.ScheduleIntervalSpec{{Every: time.Hour}}},
		Action: &client.ScheduleWorkflowAction{
			ID: uuid.NewString(), Workflow: Workflow, TaskQueue: r.TaskQueue,
		},
		Overlap: enumspb.SCHEDULE_OVERLAP_POLICY_SKIP,
		Paused:  true,
	})
	r.Require.NoError(err)
	defer func() {
		r.Require.NoError(handle.Delete(context.Background()))
	}()

	waitFor := func(running, skipped int) client.ScheduleInfo {
		var info client.ScheduleInfo
		r.Require.Eventually(func() bool {
			desc, err := handle.Describe(ctx)
			if err != nil {
				return false
			}
			info = desc.Info
			return len(info.RunningWorkflows) == running && info.NumActions == 1 &&
				info.NumActionsSkippedOverlap == skipped
		}, 10*time.Second, 100*time.Millisecond, "expected %d running and %d skipped actions", running, skipped)
		return info
	}

	// 2. Trigger once and verify one action is running.
	r.Require.NoError(handle.Trigger(ctx, client.ScheduleTriggerOptions{}))
	waitFor(1, 0)

	// 3. Trigger again while the first action is running and verify the trigger is skipped due to overlap.
	r.Require.NoError(handle.Trigger(ctx, client.ScheduleTriggerOptions{}))
	execution := waitFor(1, 1).RunningWorkflows[0]

	// 4. Unblock the workflow and verify one action was taken and one was skipped due to overlap.
	r.Require.NoError(r.Client.SignalWorkflow(ctx, execution.WorkflowID, execution.FirstExecutionRunID, "unblock", nil))
	r.Require.NoError(r.Client.GetWorkflow(ctx, execution.WorkflowID, execution.FirstExecutionRunID).Get(ctx, nil))

	waitFor(0, 1)
	return nil, nil
}
