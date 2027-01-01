package basic

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/temporalio/features/features/update/updateutil"
	"github.com/temporalio/features/harness/go/harness"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

const (
	updateAdd      = "add"
	signalFinish   = "finish"
	dedupeUpdateID = "update-with-start-dedupe"
)

var Feature = harness.Feature{
	Workflows:       Workflow,
	ExpectRunResult: "start-1:8",
	Execute: func(ctx context.Context, runner *harness.Runner) (client.WorkflowRun, error) {
		if reason := updateutil.CheckServerSupportsUpdate(ctx, runner.Client); reason != "" {
			return nil, runner.Skip(reason)
		}
		if reason := checkServerSupportsUpdateWithStart(ctx, runner.Client, runner.Namespace); reason != "" {
			return nil, runner.Skip(reason)
		}

		wfID := "update-with-start-" + uuid.NewString()

		// 1. New run
		startOp1 := runner.Client.NewWithStartWorkflowOperation(
			client.StartWorkflowOptions{
				ID:                       wfID,
				TaskQueue:                runner.TaskQueue,
				WorkflowExecutionTimeout: 1 * time.Minute,
				WorkflowIDConflictPolicy: enumspb.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING,
			},
			Workflow,
			"start-1",
		)
		updateHandle1, err := runner.Client.UpdateWithStartWorkflow(ctx, client.UpdateWithStartWorkflowOptions{
			StartWorkflowOperation: startOp1,
			UpdateOptions: client.UpdateWorkflowOptions{
				UpdateName:   updateAdd,
				Args:         []interface{}{1},
				WaitForStage: client.WorkflowUpdateStageCompleted,
			},
		})
		if reason := updateWithStartUnsupportedReason(err); reason != "" {
			return nil, runner.Skip(reason)
		}
		runner.Require.NoError(err)

		run1, err := startOp1.Get(ctx)
		runner.Require.NoError(err)
		runner.Require.Equal(wfID, run1.GetID())
		runner.Require.NotEmpty(run1.GetRunID())

		var res string
		runner.Require.NoError(updateHandle1.Get(ctx, &res))
		runner.Require.Equal("start-1:1", res)

		// 2. USE_EXISTING attaches to existing run without applying replacement start input
		startOp2 := runner.Client.NewWithStartWorkflowOperation(
			client.StartWorkflowOptions{
				ID:                       wfID,
				TaskQueue:                runner.TaskQueue,
				WorkflowExecutionTimeout: 1 * time.Minute,
				WorkflowIDConflictPolicy: enumspb.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING,
			},
			Workflow,
			"start-replacement",
		)
		updateHandle2, err := runner.Client.UpdateWithStartWorkflow(ctx, client.UpdateWithStartWorkflowOptions{
			StartWorkflowOperation: startOp2,
			UpdateOptions: client.UpdateWorkflowOptions{
				UpdateName:   updateAdd,
				Args:         []interface{}{2},
				WaitForStage: client.WorkflowUpdateStageCompleted,
			},
		})
		runner.Require.NoError(err)

		run2, err := startOp2.Get(ctx)
		runner.Require.NoError(err)
		runner.Require.Equal(run1.GetRunID(), run2.GetRunID())

		runner.Require.NoError(updateHandle2.Get(ctx, &res))
		runner.Require.Equal("start-1:3", res)

		// 3. FAIL fails on already-running workflow and leaves it untouched
		startOpFail := runner.Client.NewWithStartWorkflowOperation(
			client.StartWorkflowOptions{
				ID:                       wfID,
				TaskQueue:                runner.TaskQueue,
				WorkflowExecutionTimeout: 1 * time.Minute,
				WorkflowIDConflictPolicy: enumspb.WORKFLOW_ID_CONFLICT_POLICY_FAIL,
			},
			Workflow,
			"start-fail",
		)
		_, err = runner.Client.UpdateWithStartWorkflow(ctx, client.UpdateWithStartWorkflowOptions{
			StartWorkflowOperation: startOpFail,
			UpdateOptions: client.UpdateWorkflowOptions{
				UpdateName:   updateAdd,
				Args:         []interface{}{10},
				WaitForStage: client.WorkflowUpdateStageCompleted,
			},
		})
		var alreadyStarted *serviceerror.WorkflowExecutionAlreadyStarted
		runner.Require.ErrorAs(err, &alreadyStarted)

		// 4. Duplicate Update ID applies the state change only once
		for i := 0; i < 2; i++ {
			startOpDedupe := runner.Client.NewWithStartWorkflowOperation(
				client.StartWorkflowOptions{
					ID:                       wfID,
					TaskQueue:                runner.TaskQueue,
					WorkflowExecutionTimeout: 1 * time.Minute,
					WorkflowIDConflictPolicy: enumspb.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING,
				},
				Workflow,
				"start-dedupe",
			)
			dedupeHandle, err := runner.Client.UpdateWithStartWorkflow(ctx, client.UpdateWithStartWorkflowOptions{
				StartWorkflowOperation: startOpDedupe,
				UpdateOptions: client.UpdateWorkflowOptions{
					UpdateID:     dedupeUpdateID,
					UpdateName:   updateAdd,
					Args:         []interface{}{5},
					WaitForStage: client.WorkflowUpdateStageCompleted,
				},
			})
			runner.Require.NoError(err)
			runner.Require.NoError(dedupeHandle.Get(ctx, &res))
			runner.Require.Equal("start-1:8", res)
		}

		// 5. Validator rejection returns an error and records no WorkflowExecutionUpdateAccepted event
		rejectWfID := "update-with-start-reject-" + uuid.NewString()
		startOpReject := runner.Client.NewWithStartWorkflowOperation(
			client.StartWorkflowOptions{
				ID:                       rejectWfID,
				TaskQueue:                runner.TaskQueue,
				WorkflowExecutionTimeout: 1 * time.Minute,
				WorkflowIDConflictPolicy: enumspb.WORKFLOW_ID_CONFLICT_POLICY_FAIL,
			},
			Workflow,
			"start-reject",
		)
		rejectHandle, err := runner.Client.UpdateWithStartWorkflow(ctx, client.UpdateWithStartWorkflowOptions{
			StartWorkflowOperation: startOpReject,
			UpdateOptions: client.UpdateWorkflowOptions{
				UpdateName:   updateAdd,
				Args:         []interface{}{-1},
				WaitForStage: client.WorkflowUpdateStageCompleted,
			},
		})
		if err == nil {
			err = rejectHandle.Get(ctx, &res)
		}
		var appErr *temporal.ApplicationError
		runner.Require.ErrorAs(err, &appErr)
		runner.Require.Equal("InvalidDelta", appErr.Type())

		rejectRun, err := startOpReject.Get(ctx)
		runner.Require.NoError(err)
		runner.Require.NoError(runner.Client.SignalWorkflow(ctx, rejectRun.GetID(), rejectRun.GetRunID(), signalFinish, nil))

		var rejectResult string
		runner.Require.NoError(rejectRun.Get(ctx, &rejectResult))
		runner.Require.Equal("start-reject:0", rejectResult)

		iter := runner.Client.GetWorkflowHistory(ctx, rejectRun.GetID(), rejectRun.GetRunID(), false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
		for iter.HasNext() {
			ev, err := iter.Next()
			runner.Require.NoError(err)
			runner.Require.NotEqual(enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_UPDATE_ACCEPTED, ev.GetEventType())
			runner.Require.NotEqual(enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_UPDATE_REJECTED, ev.GetEventType())
		}

		// Finish wf-1 and verify final state + history
		runner.Require.NoError(runner.Client.SignalWorkflow(ctx, run1.GetID(), run1.GetRunID(), signalFinish, nil))
		var finalResult string
		runner.Require.NoError(run1.Get(ctx, &finalResult))
		runner.Require.Equal("start-1:8", finalResult)

		nUpdates, err := harness.GetCountCompletedUpdates(ctx, runner.Client, run1.GetID())
		runner.Require.NoError(err)
		runner.Require.Equal(3, nUpdates)

		updateutil.RequireNoUpdateRejectedEvents(ctx, runner)
		return run1, nil
	},
}

func checkServerSupportsUpdateWithStart(ctx context.Context, c client.Client, namespace string) string {
	_, err := c.WorkflowService().ExecuteMultiOperation(ctx, &workflowservice.ExecuteMultiOperationRequest{
		Namespace: namespace,
	})
	return updateWithStartUnsupportedReason(err)
}

func updateWithStartUnsupportedReason(err error) string {
	var (
		denied        *serviceerror.PermissionDenied
		unimplemented *serviceerror.Unimplemented
	)
	switch {
	case errors.As(err, &denied):
		return "server support for update-with-start is disabled; set frontend.enableExecuteMultiOperation=true in dynamic config to enable"
	case errors.As(err, &unimplemented):
		return "server does not support update-with-start (ExecuteMultiOperation unimplemented or disabled)"
	default:
		return ""
	}
}

func validateNonNegative(delta int) error {
	if delta < 0 {
		return temporal.NewApplicationError(fmt.Sprintf("delta must be non-negative: %d", delta), "InvalidDelta")
	}
	return nil
}

func Workflow(ctx workflow.Context, initial string) (string, error) {
	state := initial
	counter := 0

	if err := workflow.SetUpdateHandlerWithOptions(
		ctx,
		updateAdd,
		func(ctx workflow.Context, delta int) (string, error) {
			counter += delta
			return fmt.Sprintf("%s:%d", state, counter), nil
		},
		workflow.UpdateHandlerOptions{Validator: validateNonNegative},
	); err != nil {
		return "", err
	}

	workflow.GetSignalChannel(ctx, signalFinish).Receive(ctx, nil)
	return fmt.Sprintf("%s:%d", state, counter), nil
}
