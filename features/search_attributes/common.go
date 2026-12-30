package search_attributes

import (
	"context"
	"fmt"
	"time"

	"github.com/temporalio/features/harness/go/harness"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

var Keyword = temporal.NewSearchAttributeKeyKeyword("FeaturesKeyword")
var Number = temporal.NewSearchAttributeKeyInt64("FeaturesInt")

func CheckWorkflowValues(ctx workflow.Context, wantKeyword string, wantInt int64, present bool) error {
	attrs := workflow.GetTypedSearchAttributes(ctx)
	gotKeyword, hasKeyword := attrs.GetKeyword(Keyword)
	gotInt, hasInt := attrs.GetInt64(Number)
	if hasKeyword != present || hasInt != present || (present && (gotKeyword != wantKeyword || gotInt != wantInt)) {
		return fmt.Errorf("unexpected typed workflow search attributes: keyword=%q (%t), int=%d (%t)", gotKeyword, hasKeyword, gotInt, hasInt)
	}
	return nil
}

func StartOptions(opts *client.StartWorkflowOptions) {
	opts.TypedSearchAttributes = temporal.NewSearchAttributes(Keyword.ValueSet("old"), Number.ValueSet(1))
}

func CheckStarted(r *harness.Runner, started []*commonpb.SearchAttributes) {
	r.Require.Len(started, 1)
	checkValues(r, started[0], "old", 1)
}

func checkValues(r *harness.Runner, attrs *commonpb.SearchAttributes, wantKeyword string, wantInt int64) {
	dc := converter.GetDefaultDataConverter()
	var gotKeyword string
	var gotInt int64
	fields := attrs.GetIndexedFields()
	r.Require.NotNil(fields[Keyword.GetName()])
	r.Require.NotNil(fields[Number.GetName()])
	r.Require.NoError(dc.FromPayload(fields[Keyword.GetName()], &gotKeyword))
	r.Require.NoError(dc.FromPayload(fields[Number.GetName()], &gotInt))
	r.Require.Equal(wantKeyword, gotKeyword)
	r.Require.Equal(wantInt, gotInt)
}

func CheckStage(ctx context.Context, r *harness.Runner, run client.WorkflowRun, wantKeyword string, wantInt int64, present bool) {
	desc, err := r.Client.DescribeWorkflowExecution(ctx, run.GetID(), run.GetRunID())
	r.Require.NoError(err)
	attrs := desc.GetWorkflowExecutionInfo().GetSearchAttributes()
	predicate := "FeaturesKeyword IS NULL AND FeaturesInt IS NULL AND ExecutionStatus = 'Running'"
	if present {
		checkValues(r, attrs, wantKeyword, wantInt)
		predicate = fmt.Sprintf("FeaturesKeyword = '%s' AND FeaturesInt = %d", wantKeyword, wantInt)
	} else {
		r.Require.NotContains(attrs.GetIndexedFields(), Keyword.GetName())
		r.Require.NotContains(attrs.GetIndexedFields(), Number.GetName())
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	query := fmt.Sprintf("WorkflowId = '%s' AND %s", run.GetID(), predicate)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		resp, err := r.Client.ListWorkflow(ctx, &workflowservice.ListWorkflowExecutionsRequest{Query: query})
		r.Require.NoError(err, "Visibility query: %s", query)
		for _, execution := range resp.GetExecutions() {
			if execution.GetExecution().GetRunId() == run.GetRunID() {
				return
			}
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			r.Require.FailNowf("Visibility did not find the run", "query: %s", query)
		}
	}
}
