package across_reset

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/temporalio/features/harness/go/harness"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

const (
	updateName   = "add"
	updateID     = "test-update"
	rejectedID   = "rejected-on-original"
	followUpID   = "follow-up"
	invalidDelta = "invalid delta"
	waitTimeout  = 30 * time.Second
)

var Feature = harness.Feature{
	Workflows: Workflow,
	Execute:   execute,
}

func Workflow(ctx workflow.Context) (int, error) {
	enabled, released, finished := false, false, false
	count := 0
	if err := workflow.SetQueryHandler(ctx, "enabled", func() (bool, error) { return enabled, nil }); err != nil {
		return 0, err
	}
	if err := workflow.SetUpdateHandlerWithOptions(ctx, updateName,
		func(ctx workflow.Context, delta int, blocked bool) (int, error) {
			if blocked {
				if err := workflow.Await(ctx, func() bool { return released }); err != nil {
					return 0, err
				}
			}
			count += delta
			return count, nil
		},
		workflow.UpdateHandlerOptions{Validator: func(delta int, _ bool) error {
			if delta == 0 || (delta < 0 && !enabled) {
				return temporal.NewNonRetryableApplicationError(invalidDelta, "InvalidDelta", nil)
			}
			return nil
		}},
	); err != nil {
		return 0, err
	}
	selector := workflow.NewSelector(ctx)
	for _, signal := range []struct {
		name   string
		target *bool
	}{{"enable", &enabled}, {"release", &released}, {"finish", &finished}} {
		selector.AddReceive(workflow.GetSignalChannel(ctx, signal.name), func(c workflow.ReceiveChannel, _ bool) {
			c.Receive(ctx, nil)
			*signal.target = true
		})
	}
	for !finished {
		selector.Select(ctx)
	}
	return count, nil
}

func execute(ctx context.Context, r *harness.Runner) (client.WorkflowRun, error) {
	var resetRun client.WorkflowRun
	for _, scenario := range []struct {
		delta           int
		reject, blocked bool
	}{
		// 1. Reapplied and accepted
		{delta: 2},
		// 2. Reapplied and rejected
		{delta: -2, reject: true},
		// 3. Reset before Update completion
		{delta: 3, blocked: true},
	} {
		original, err := r.ExecuteDefault(ctx)
		r.Require.NoError(err)
		boundary, err := r.WaitForEvent(ctx, original, func(e *historypb.HistoryEvent) bool {
			return e.GetWorkflowTaskCompletedEventAttributes() != nil
		}, waitTimeout)
		r.Require.NoError(err)

		stage := client.WorkflowUpdateStageCompleted
		// 2. Enable Update A on the original run.
		if scenario.reject {
			r.Require.NoError(r.Client.SignalWorkflow(ctx, original.GetID(), original.GetRunID(), "enable", nil))
			r.Require.NoError(r.QueryUntilEventually(ctx, original, "enabled", true, 100*time.Millisecond, waitTimeout))
		}
		// 3. Wait for acceptance without completing the Update.
		if scenario.blocked {
			stage = client.WorkflowUpdateStageAccepted
		}
		handle, err := startUpdate(ctx, r, original, updateID, stage, scenario.delta, scenario.blocked)
		r.Require.NoError(err)
		if !scenario.blocked {
			checkUpdateResult(ctx, r, handle, scenario.delta)
		}
		// 2. Verify that the original run rejects Update B.
		if scenario.reject {
			handle, err := startUpdate(ctx, r, original, rejectedID, client.WorkflowUpdateStageCompleted, 0, false)
			r.Require.NoError(err)
			var failure *temporal.ApplicationError
			r.Require.ErrorAs(handle.Get(ctx, nil), &failure)
			r.Require.Equal("InvalidDelta", failure.Type())
		}
		checkHistory(ctx, r, original, nil, 0, stage == client.WorkflowUpdateStageCompleted, false, false)

		var excludes []enumspb.ResetReapplyExcludeType
		// 2. Exclude the enable signal so the reset run rejects Update A.
		if scenario.reject {
			excludes = []enumspb.ResetReapplyExcludeType{enumspb.RESET_REAPPLY_EXCLUDE_TYPE_SIGNAL}
		}
		reset, err := r.Client.ResetWorkflowExecution(ctx, &workflowservice.ResetWorkflowExecutionRequest{
			Namespace:                 r.Namespace,
			WorkflowExecution:         &commonpb.WorkflowExecution{WorkflowId: original.GetID(), RunId: original.GetRunID()},
			Reason:                    "verify Update reapplication",
			RequestId:                 uuid.NewString(),
			WorkflowTaskFinishEventId: boundary.GetEventId(),
			ResetReapplyExcludeTypes:  excludes,
		})
		r.Require.NoError(err)
		r.Require.NotEmpty(reset.GetRunId())
		r.Require.NotEqual(original.GetRunID(), reset.GetRunId())
		resetRun = r.Client.GetWorkflow(ctx, original.GetID(), reset.GetRunId())

		expected := 0
		followUp := !scenario.reject && !scenario.blocked
		if !scenario.reject {
			_, err := r.WaitForEvent(ctx, resetRun, func(e *historypb.HistoryEvent) bool {
				return e.GetWorkflowExecutionUpdateAcceptedEventAttributes().GetProtocolInstanceId() == updateID
			}, waitTimeout)
			r.Require.NoError(err)
			// 3. Verify the Update is still pending before releasing it on the reset run.
			if scenario.blocked {
				checkHistory(ctx, r, resetRun, original, boundary.GetEventId(), false, false, false)
				r.Require.NoError(r.Client.SignalWorkflow(ctx, resetRun.GetID(), resetRun.GetRunID(), "release", nil))
			}
			handle := r.Client.GetWorkflowUpdateHandle(client.GetWorkflowUpdateHandleOptions{
				WorkflowID: resetRun.GetID(), RunID: resetRun.GetRunID(), UpdateID: updateID,
			})
			checkUpdateResult(ctx, r, handle, scenario.delta)
			expected = scenario.delta
		}
		// 1. Send a fresh Update after the reapplied Update completes.
		if followUp {
			const followUpDelta = 5
			handle, err := startUpdate(ctx, r, resetRun, followUpID, client.WorkflowUpdateStageCompleted, followUpDelta, false)
			r.Require.NoError(err)
			expected += followUpDelta
			checkUpdateResult(ctx, r, handle, expected)
		}

		r.Require.NoError(r.Client.SignalWorkflow(ctx, resetRun.GetID(), resetRun.GetRunID(), "finish", nil))
		var result int
		r.Require.NoError(resetRun.Get(ctx, &result))
		r.Require.Equal(expected, result)
		checkHistory(ctx, r, resetRun, original, boundary.GetEventId(), !scenario.reject, scenario.reject, followUp)
	}
	return resetRun, nil
}

func startUpdate(ctx context.Context, r *harness.Runner, run client.WorkflowRun, id string, stage client.WorkflowUpdateStage, delta int, blocked bool) (client.WorkflowUpdateHandle, error) {
	return r.Client.UpdateWorkflow(ctx, client.UpdateWorkflowOptions{
		WorkflowID: run.GetID(), RunID: run.GetRunID(), UpdateID: id, UpdateName: updateName,
		WaitForStage: stage, Args: []interface{}{delta, blocked},
	})
}

func checkUpdateResult(ctx context.Context, r *harness.Runner, handle client.WorkflowUpdateHandle, expected int) {
	var result int
	r.Require.NoError(handle.Get(ctx, &result))
	r.Require.Equal(expected, result)
}

func checkHistory(ctx context.Context, r *harness.Runner, run, original client.WorkflowRun, boundary int64, completed, rejected, followUp bool) {
	iter := r.Client.GetWorkflowHistory(ctx, run.GetID(), run.GetRunID(), false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	var reset, admitted, accepted, completion int64
	var followUpAccepted, followUpCompleted int64
	for iter.HasNext() {
		e, err := iter.Next()
		r.Require.NoError(err)
		if e.GetEventId() == boundary {
			failure := e.GetWorkflowTaskFailedEventAttributes()
			r.Require.Equal(enumspb.WORKFLOW_TASK_FAILED_CAUSE_RESET_WORKFLOW, failure.GetCause())
			r.Require.Equal(original.GetRunID(), failure.GetBaseRunId())
			r.Require.Equal(run.GetRunID(), failure.GetNewRunId())
			reset = e.GetEventId()
		}
		switch e.GetEventType() {
		case enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_UPDATE_ADMITTED:
			a := e.GetWorkflowExecutionUpdateAdmittedEventAttributes()
			r.Require.Equal(updateID, a.GetRequest().GetMeta().GetUpdateId())
			r.Require.Equal(enumspb.UPDATE_ADMITTED_EVENT_ORIGIN_REAPPLY, a.GetOrigin())
			r.Require.Zero(admitted)
			admitted = e.GetEventId()
		case enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_UPDATE_ACCEPTED:
			if e.GetWorkflowExecutionUpdateAcceptedEventAttributes().GetProtocolInstanceId() == followUpID {
				r.Require.True(followUp)
				r.Require.Zero(followUpAccepted)
				followUpAccepted = e.GetEventId()
				continue
			}
			r.Require.Equal(updateID, e.GetWorkflowExecutionUpdateAcceptedEventAttributes().GetProtocolInstanceId())
			r.Require.Zero(accepted)
			accepted = e.GetEventId()
		case enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_UPDATE_COMPLETED:
			if followUpAccepted != 0 && e.GetWorkflowExecutionUpdateCompletedEventAttributes().GetAcceptedEventId() == followUpAccepted {
				r.Require.Zero(followUpCompleted)
				followUpCompleted = e.GetEventId()
				continue
			}
			r.Require.Equal(accepted, e.GetWorkflowExecutionUpdateCompletedEventAttributes().GetAcceptedEventId())
			r.Require.Zero(completion)
			completion = e.GetEventId()
		case enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_UPDATE_REJECTED:
			r.Require.FailNow("unexpected Update rejection event")
		}
	}
	if original != nil {
		r.Require.Equal(boundary, reset)
		r.Require.Greater(admitted, reset)
	} else {
		r.Require.Zero(admitted)
	}
	if rejected {
		r.Require.Zero(accepted)
	} else {
		r.Require.Greater(accepted, admitted)
	}
	if completed {
		r.Require.Greater(completion, accepted)
	} else {
		r.Require.Zero(completion)
	}
	if followUp {
		r.Require.Greater(followUpAccepted, completion)
		r.Require.Greater(followUpCompleted, followUpAccepted)
	}
}
