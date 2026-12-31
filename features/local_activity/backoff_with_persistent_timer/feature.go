package backoff_with_persistent_timer

import (
	"context"
	"errors"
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

const retryBackoff = 4 * time.Second

var Feature = harness.Feature{
	Workflows:       Workflow,
	Activities:      FailOnce,
	ExpectRunResult: "retry-input:2",
	StartWorkflowOptionsMutator: func(opts *client.StartWorkflowOptions) {
		// The Go SDK uses the workflow task timeout as its local retry threshold.
		opts.WorkflowTaskTimeout = 3 * time.Second
	},
	CheckHistory: checkHistory,
}

func Workflow(ctx workflow.Context) (string, error) {
	ctx = workflow.WithLocalActivityOptions(ctx, workflow.LocalActivityOptions{
		ScheduleToCloseTimeout: time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval: retryBackoff,
			MaximumAttempts: 2,
		},
	})
	var result string
	err := workflow.ExecuteLocalActivity(ctx, FailOnce, "retry-input").Get(ctx, &result)
	return result, err
}

func FailOnce(ctx context.Context, input string) (string, error) {
	attempt := activity.GetInfo(ctx).Attempt
	if attempt == 1 {
		return "", errors.New("first attempt fails")
	}
	return fmt.Sprintf("%s:%d", input, attempt), nil
}

func checkHistory(ctx context.Context, runner *harness.Runner, run client.WorkflowRun) error {
	history := runner.Client.GetWorkflowHistory(ctx, run.GetID(), run.GetRunID(), false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	marker, err := harness.FindEvent(history, func(event *historypb.HistoryEvent) bool {
		attrs := event.GetMarkerRecordedEventAttributes()
		return attrs.GetMarkerName() == "LocalActivity" && attrs.GetFailure() != nil
	})
	if err != nil {
		return err
	}
	if marker == nil {
		return errors.New("no local activity failure marker recorded in history")
	}
	timer, err := harness.FindEvent(history, func(event *historypb.HistoryEvent) bool {
		attrs := event.GetTimerStartedEventAttributes()
		return attrs != nil &&
			attrs.GetStartToFireTimeout().AsDuration() == retryBackoff &&
			attrs.GetWorkflowTaskCompletedEventId() == marker.GetMarkerRecordedEventAttributes().GetWorkflowTaskCompletedEventId()
	})
	if err != nil {
		return err
	}
	if timer == nil {
		return errors.New("no retry backoff timer started in the same workflow task as the failure marker")
	}
	fired, err := harness.FindEvent(history, func(event *historypb.HistoryEvent) bool {
		return event.GetTimerFiredEventAttributes().GetStartedEventId() == timer.GetEventId()
	})
	if err != nil {
		return err
	}
	if fired == nil {
		return errors.New("retry backoff timer did not fire")
	}
	return runner.CheckHistoryDefault(ctx, run)
}
