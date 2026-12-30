package set

import (
	"context"

	"github.com/temporalio/features/features/search_attributes"
	"github.com/temporalio/features/harness/go/harness"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"
)

var Feature = harness.Feature{
	Workflows:                   Workflow,
	StartWorkflowOptionsMutator: search_attributes.StartOptions,
	CheckResult:                 checkResult,
}

func Workflow(ctx workflow.Context) error {
	// 1. Workflow info
	return search_attributes.CheckWorkflowValues(ctx, "old", 1, true)
}

func checkResult(ctx context.Context, r *harness.Runner, run client.WorkflowRun) error {
	r.Require.NoError(run.Get(ctx, nil))
	// 2. Describe; 3. Visibility
	search_attributes.CheckStage(ctx, r, run, "old", 1, true)
	// 2. History
	history := r.Client.GetWorkflowHistory(ctx, run.GetID(), run.GetRunID(), false, 0)
	var started []*commonpb.SearchAttributes
	for history.HasNext() {
		event, err := history.Next()
		r.Require.NoError(err)
		if a := event.GetWorkflowExecutionStartedEventAttributes(); a != nil {
			started = append(started, a.GetSearchAttributes())
		}
	}
	search_attributes.CheckStarted(r, started)
	return nil
}
