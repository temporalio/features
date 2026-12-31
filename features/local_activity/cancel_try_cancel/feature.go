package cancel_try_cancel

import (
	"context"
	"fmt"
	"time"

	"github.com/temporalio/features/harness/go/harness"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

var Feature = harness.Feature{
	Workflows:       Workflow,
	Activities:      CancellableActivity,
	ExpectRunResult: "cancelled",
	CheckHistory:    checkHistory,
	StartWorkflowOptionsMutator: func(opts *client.StartWorkflowOptions) {
		opts.WorkflowExecutionTimeout = workflowTimeout
	},
}

const workflowTimeout = time.Minute

func Workflow(ctx workflow.Context) (string, error) {
	actCtx, cancel := workflow.WithCancel(workflow.WithLocalActivityOptions(ctx, workflow.LocalActivityOptions{
		ScheduleToCloseTimeout: 45 * time.Second,
		RetryPolicy:            harness.RetryDisabled,
	}))
	future := workflow.ExecuteLocalActivity(actCtx, CancellableActivity)
	workflow.GetSignalChannel(ctx, "activity-started").Receive(ctx, nil)
	cancel()
	if err := future.Get(ctx, nil); !temporal.IsCanceledError(err) {
		return "", harness.AppErrorf("expected local activity cancellation, got %v", err)
	}
	workflow.GetSignalChannel(ctx, "activity-cancelled").Receive(ctx, nil)
	return "cancelled", nil
}

func CancellableActivity(ctx context.Context) error {
	execution := activity.GetInfo(ctx).WorkflowExecution
	c := activity.GetClient(ctx)
	startCtx, cancelStart := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	err := c.SignalWorkflow(startCtx, execution.ID, execution.RunID, "activity-started", nil)
	cancelStart()
	if err != nil {
		return err
	}
	<-ctx.Done()
	if ctx.Err() != context.Canceled {
		return ctx.Err()
	}
	notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := c.SignalWorkflow(notifyCtx, execution.ID, execution.RunID, "activity-cancelled", nil); err != nil {
		return err
	}
	// A wait-for-completion regression must hit the workflow timeout before the activity can exit.
	waitCtx, cancelWait := context.WithTimeout(context.WithoutCancel(ctx), workflowTimeout+30*time.Second)
	defer cancelWait()
	return c.GetWorkflow(waitCtx, execution.ID, execution.RunID).Get(waitCtx, nil)
}

func checkHistory(ctx context.Context, runner *harness.Runner, run client.WorkflowRun) error {
	history := runner.Client.GetWorkflowHistory(ctx, run.GetID(), run.GetRunID(), false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	for history.HasNext() {
		event, err := history.Next()
		if err != nil {
			return err
		}
		if event.GetEventType() == enumspb.EVENT_TYPE_ACTIVITY_TASK_CANCEL_REQUESTED {
			return fmt.Errorf("unexpected server-side activity cancellation")
		}
	}
	history = runner.Client.GetWorkflowHistory(ctx, run.GetID(), run.GetRunID(), false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	marker, err := harness.FindEvent(history, func(event *historypb.HistoryEvent) bool {
		attrs := event.GetMarkerRecordedEventAttributes()
		return attrs.GetMarkerName() == "LocalActivity" && attrs.GetFailure().GetCanceledFailureInfo() != nil
	})
	if err != nil {
		return err
	}
	if marker == nil {
		return fmt.Errorf("no cancelled LocalActivity marker recorded in history")
	}
	return runner.CheckHistoryDefault(ctx, run)
}
