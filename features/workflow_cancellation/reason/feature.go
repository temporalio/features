package reason

import (
	"context"
	"errors"

	"github.com/temporalio/features/harness/go/harness"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"
)

const CancelReason = "cancelled by the client"

var Feature = harness.Feature{
	Workflows:       Workflow,
	ExpectRunResult: CancelReason,
	Execute: func(ctx context.Context, runner *harness.Runner) (client.WorkflowRun, error) {
		run, err := runner.ExecuteDefault(ctx)
		if err != nil {
			return nil, err
		}
		err = runner.Client.CancelWorkflowWithOptions(ctx, client.CancelWorkflowOptions{
			WorkflowID: run.GetID(),
			RunID:      run.GetRunID(),
			Reason:     CancelReason,
		})
		if err != nil {
			return nil, err
		}
		return run, nil
	},
}

func Workflow(ctx workflow.Context) (string, error) {
	if err := workflow.Await(ctx, func() bool { return false }); err == nil {
		return "", errors.New("await returned without a cancellation")
	}
	return workflow.Cause(ctx).Error(), nil
}
