package complete_immediately

import (
	"context"
	"fmt"
	"time"

	"github.com/temporalio/features/harness/go/harness"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"
)

var Feature = harness.Feature{
	Workflows:       Workflow,
	Activities:      Echo,
	ExpectRunResult: "echo",
	CheckHistory:    checkHistory,
}

func Workflow(ctx workflow.Context) (string, error) {
	ctx = workflow.WithLocalActivityOptions(ctx, workflow.LocalActivityOptions{
		StartToCloseTimeout: time.Minute,
	})
	var result string
	err := workflow.ExecuteLocalActivity(ctx, Echo).Get(ctx, &result)
	return result, err
}

func Echo() (string, error) {
	return "echo", nil
}

func checkHistory(ctx context.Context, runner *harness.Runner, run client.WorkflowRun) error {
	history := runner.Client.GetWorkflowHistory(ctx, run.GetID(), run.GetRunID(), false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	firstCompleted, err := harness.FindEvent(history, func(event *historypb.HistoryEvent) bool {
		return event.GetEventType() == enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED
	})
	if err != nil {
		return err
	}
	if firstCompleted == nil {
		return fmt.Errorf("no completed workflow task recorded in history")
	}
	marker, err := harness.FindEvent(history, func(event *historypb.HistoryEvent) bool {
		return event.GetMarkerRecordedEventAttributes().GetMarkerName() == "LocalActivity"
	})
	if err != nil {
		return err
	}
	if marker == nil {
		return fmt.Errorf("no LocalActivity marker recorded in history")
	}
	if got, want := marker.GetMarkerRecordedEventAttributes().GetWorkflowTaskCompletedEventId(), firstCompleted.GetEventId(); got != want {
		return fmt.Errorf("LocalActivity marker belongs to workflow task completion %d, want first completion %d", got, want)
	}
	return runner.CheckHistoryDefault(ctx, run)
}
