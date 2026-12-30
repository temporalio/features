package upsert

import (
	"context"

	"github.com/temporalio/features/features/search_attributes"
	"github.com/temporalio/features/harness/go/harness"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/workflow"
)

var Feature = harness.Feature{
	Workflows:                   Workflow,
	StartWorkflowOptionsMutator: search_attributes.StartOptions,
	CheckResult:                 checkResult,
}

func Workflow(ctx workflow.Context) error {
	if err := search_attributes.CheckWorkflowValues(ctx, "old", 1, true); err != nil {
		return err
	}
	if err := workflow.SetUpdateHandler(ctx, "change", func(ctx workflow.Context, unset bool) error {
		if unset {
			// 2. Unset
			if err := workflow.UpsertTypedSearchAttributes(ctx, search_attributes.Keyword.ValueUnset(), search_attributes.Number.ValueUnset()); err != nil {
				return err
			}
			return search_attributes.CheckWorkflowValues(ctx, "", 0, false)
		}
		// 1. Overwrite
		if err := workflow.UpsertTypedSearchAttributes(ctx, search_attributes.Keyword.ValueSet("new")); err != nil {
			return err
		}
		return search_attributes.CheckWorkflowValues(ctx, "new", 1, true)
	}); err != nil {
		return err
	}
	// Keep the run open so the close record cannot mask an unindexed unset.
	workflow.GetSignalChannel(ctx, "finish").Receive(ctx, nil)
	return nil
}

func checkResult(ctx context.Context, r *harness.Runner, run client.WorkflowRun) error {
	search_attributes.CheckStage(ctx, r, run, "old", 1, true)
	// 1. Overwrite; 2. Unset while running
	for _, unset := range []bool{false, true} {
		update, err := r.Client.UpdateWorkflow(ctx, client.UpdateWorkflowOptions{
			WorkflowID: run.GetID(), RunID: run.GetRunID(), UpdateName: "change",
			Args: []any{unset}, WaitForStage: client.WorkflowUpdateStageCompleted,
		})
		r.Require.NoError(err)
		r.Require.NoError(update.Get(ctx, nil))
		search_attributes.CheckStage(ctx, r, run, "new", 1, !unset)
	}
	// Signal only after Visibility shows both keys unset on the running execution.
	r.Require.NoError(r.Client.SignalWorkflow(ctx, run.GetID(), run.GetRunID(), "finish", nil))
	r.Require.NoError(run.Get(ctx, nil))
	// 3. History
	history := r.Client.GetWorkflowHistory(ctx, run.GetID(), run.GetRunID(), false, 0)
	var started []*commonpb.SearchAttributes
	var updates []*commonpb.SearchAttributes
	for history.HasNext() {
		event, err := history.Next()
		r.Require.NoError(err)
		if a := event.GetWorkflowExecutionStartedEventAttributes(); a != nil {
			started = append(started, a.GetSearchAttributes())
		}
		if a := event.GetUpsertWorkflowSearchAttributesEventAttributes(); a != nil {
			updates = append(updates, a.GetSearchAttributes())
		}
	}
	search_attributes.CheckStarted(r, started)
	r.Require.Len(updates, 2)
	fields := updates[0].GetIndexedFields()
	r.Require.NotContains(fields, search_attributes.Number.GetName())
	payload := fields[search_attributes.Keyword.GetName()]
	r.Require.NotNil(payload)
	var value string
	r.Require.NoError(converter.GetDefaultDataConverter().FromPayload(payload, &value))
	r.Require.Equal("new", value)
	for _, name := range []string{search_attributes.Keyword.GetName(), search_attributes.Number.GetName()} {
		payload := updates[1].GetIndexedFields()[name]
		r.Require.NotNil(payload, name)
		var value any
		r.Require.NoError(converter.GetDefaultDataConverter().FromPayload(payload, &value))
		r.Require.Nil(value, name)
	}
	return nil
}
