package overlap_buffer_one

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/temporalio/features/harness/go/harness"
	enumspb "go.temporal.io/api/enums/v1"
	schedulepb "go.temporal.io/api/schedule/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"
)

var Feature = harness.Feature{Workflows: Workflow, Execute: Execute}

func Workflow(ctx workflow.Context) error {
	workflow.GetSignalChannel(ctx, "unblock").Receive(ctx, nil)
	return nil
}

func Execute(ctx context.Context, r *harness.Runner) (client.WorkflowRun, error) {
	// 1. Create a paused BUFFER_ONE schedule with a blocking workflow.
	handle, err := r.Client.ScheduleClient().Create(ctx, client.ScheduleOptions{
		ID:   uuid.NewString(),
		Spec: client.ScheduleSpec{Intervals: []client.ScheduleIntervalSpec{{Every: time.Hour}}},
		Action: &client.ScheduleWorkflowAction{
			ID: uuid.NewString(), Workflow: Workflow, TaskQueue: r.TaskQueue,
		},
		Overlap: enumspb.SCHEDULE_OVERLAP_POLICY_BUFFER_ONE,
		Paused:  true,
	})
	r.Require.NoError(err)
	defer func() {
		r.Require.NoError(handle.Delete(context.Background()))
	}()

	waitFor := func(running int, actions, buffered, skipped int64) *schedulepb.ScheduleInfo {
		var info *schedulepb.ScheduleInfo
		r.Require.Eventually(func() bool {
			desc, err := r.Client.WorkflowService().DescribeSchedule(ctx, &workflowservice.DescribeScheduleRequest{
				Namespace: r.Namespace, ScheduleId: handle.GetID(),
			})
			if err != nil {
				return false
			}
			info = desc.GetInfo()
			return len(info.GetRunningWorkflows()) == running && info.GetActionCount() == actions &&
				info.GetBufferSize() == buffered && info.GetOverlapSkipped() == skipped
		}, 10*time.Second, 100*time.Millisecond, "expected %d running, %d taken, %d buffered, and %d skipped actions", running, actions, buffered, skipped)
		return info
	}

	trigger := func() { r.Require.NoError(handle.Trigger(ctx, client.ScheduleTriggerOptions{})) }
	unblock := func(workflowID, runID string) {
		r.Require.NoError(r.Client.SignalWorkflow(ctx, workflowID, runID, "unblock", nil))
		r.Require.NoError(r.Client.GetWorkflow(ctx, workflowID, runID).Get(ctx, nil))
	}

	// 2. Trigger once and verify one action is running.
	trigger()
	waitFor(1, 1, 0, 0)

	// 3. Trigger twice more while the first action is running.
	//    Verify one is buffered and one is skipped due to overlap.
	trigger()
	waitFor(1, 1, 1, 0)

	trigger()
	first := waitFor(1, 1, 1, 1).GetRunningWorkflows()[0]

	// 4. Unblock the first workflow, verify the buffered action starts a new run, then unblock it.
	//    Verify two actions were taken, none are buffered, and one was skipped due to overlap.
	unblock(first.GetWorkflowId(), first.GetRunId())

	second := waitFor(1, 2, 0, 1).GetRunningWorkflows()[0]
	r.Require.NotEqual(first.GetRunId(), second.GetRunId())

	unblock(second.GetWorkflowId(), second.GetRunId())

	waitFor(0, 2, 0, 1)
	return nil, nil
}
