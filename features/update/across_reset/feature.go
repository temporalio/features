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
	reappliedAndAccepted(ctx, r)
	reappliedAndRejected(ctx, r)
	return resetBeforeCompletion(ctx, r), nil
}

func reappliedAndAccepted(ctx context.Context, r *harness.Runner) {
	original, resetPoint := startRun(ctx, r)
	checkUpdateResult(ctx, r, startUpdate(ctx, r, original, updateID, client.WorkflowUpdateStageCompleted, 2, false), 2)

	// Reset to before the original Update, then wait for it without resending it.
	reset := resetRun(ctx, r, original, resetPoint)
	checkUpdateResult(ctx, r, waitForReappliedAcceptance(ctx, r, reset), 2)
	checkUpdateResult(ctx, r, startUpdate(ctx, r, reset, followUpID, client.WorkflowUpdateStageCompleted, 5, false), 7)
	r.Require.Equal(7, finishRun(ctx, r, reset))

	// History distinguishes the reapplied Update from the fresh one and proves their order.
	updates := readUpdates(ctx, r, reset)
	reapplied, fresh := updates[updateID], updates[followUpID]
	r.Require.Len(updates, 2)
	r.Require.Greater(reapplied.admitted, resetPoint)
	r.Require.Greater(reapplied.accepted, reapplied.admitted)
	r.Require.Greater(reapplied.completed, reapplied.accepted)
	r.Require.Zero(fresh.admitted)
	r.Require.Greater(fresh.accepted, reapplied.completed)
	r.Require.Greater(fresh.completed, fresh.accepted)
}

func reappliedAndRejected(ctx context.Context, r *harness.Runner) {
	// On the original run, the signal allows Update A to complete but does not allow Update B.
	original, resetPoint := startRun(ctx, r)
	signal(ctx, r, original, "enable")
	r.Require.NoError(r.QueryUntilEventually(ctx, original, "enabled", true, 100*time.Millisecond, waitTimeout))
	checkUpdateResult(ctx, r, startUpdate(ctx, r, original, updateID, client.WorkflowUpdateStageCompleted, -2, false), -2)

	rejected := startUpdate(ctx, r, original, rejectedID, client.WorkflowUpdateStageCompleted, 0, false)
	var failure *temporal.ApplicationError
	r.Require.ErrorAs(rejected.Get(ctx, nil), &failure)
	r.Require.Equal("InvalidDelta", failure.Type())
	originalUpdates := readUpdates(ctx, r, original)
	r.Require.NotContains(originalUpdates, rejectedID)
	r.Require.Len(originalUpdates, 1)
	updateA := originalUpdates[updateID]
	r.Require.Zero(updateA.admitted)
	r.Require.Greater(updateA.accepted, resetPoint)
	r.Require.Greater(updateA.completed, updateA.accepted)

	// Exclude the signal from reapplication so Update A is invalid on the reset run.
	reset := resetRun(ctx, r, original, resetPoint, enumspb.RESET_REAPPLY_EXCLUDE_TYPE_SIGNAL)
	r.Require.Zero(finishRun(ctx, r, reset))

	// Check the closed run: A was readmitted but never accepted or completed, and B is absent.
	updates := readUpdates(ctx, r, reset)
	r.Require.NotContains(updates, rejectedID)
	r.Require.Len(updates, 1)
	reapplied := updates[updateID]
	r.Require.Greater(reapplied.admitted, resetPoint)
	r.Require.Zero(reapplied.accepted)
	r.Require.Zero(reapplied.completed)
}

func resetBeforeCompletion(ctx context.Context, r *harness.Runner) client.WorkflowRun {
	// Leave the Update accepted but incomplete on the original run.
	original, resetPoint := startRun(ctx, r)
	startUpdate(ctx, r, original, updateID, client.WorkflowUpdateStageAccepted, 3, true)
	originalUpdates := readUpdates(ctx, r, original)
	r.Require.Len(originalUpdates, 1)
	inFlight := originalUpdates[updateID]
	r.Require.Zero(inFlight.admitted)
	r.Require.Greater(inFlight.accepted, resetPoint)
	r.Require.Zero(inFlight.completed)

	// The same Update must still be incomplete after acceptance on the reset run.
	reset := resetRun(ctx, r, original, resetPoint)
	handle := waitForReappliedAcceptance(ctx, r, reset)
	reapplied := readUpdates(ctx, r, reset)[updateID]
	r.Require.Greater(reapplied.admitted, resetPoint)
	r.Require.Greater(reapplied.accepted, reapplied.admitted)
	r.Require.Zero(reapplied.completed)

	// Release only the reset run and verify that the Update changes state once.
	signal(ctx, r, reset, "release")
	checkUpdateResult(ctx, r, handle, 3)
	r.Require.Equal(3, finishRun(ctx, r, reset))
	updates := readUpdates(ctx, r, reset)
	r.Require.Len(updates, 1)
	r.Require.Greater(updates[updateID].completed, reapplied.accepted)
	return reset
}

func startRun(ctx context.Context, r *harness.Runner) (client.WorkflowRun, int64) {
	run, err := r.ExecuteDefault(ctx)
	r.Require.NoError(err)
	firstTask, err := r.WaitForEvent(ctx, run, func(e *historypb.HistoryEvent) bool {
		return e.GetWorkflowTaskCompletedEventAttributes() != nil
	}, waitTimeout)
	r.Require.NoError(err)
	return run, firstTask.GetEventId()
}

func resetRun(ctx context.Context, r *harness.Runner, original client.WorkflowRun, resetPoint int64, excludes ...enumspb.ResetReapplyExcludeType) client.WorkflowRun {
	reset, err := r.Client.ResetWorkflowExecution(ctx, &workflowservice.ResetWorkflowExecutionRequest{
		Namespace:                 r.Namespace,
		WorkflowExecution:         &commonpb.WorkflowExecution{WorkflowId: original.GetID(), RunId: original.GetRunID()},
		Reason:                    "verify Update reapplication",
		RequestId:                 uuid.NewString(),
		WorkflowTaskFinishEventId: resetPoint,
		ResetReapplyExcludeTypes:  excludes,
	})
	r.Require.NoError(err)
	r.Require.NotEmpty(reset.GetRunId())
	r.Require.NotEqual(original.GetRunID(), reset.GetRunId())
	run := r.Client.GetWorkflow(ctx, original.GetID(), reset.GetRunId())
	event, err := r.WaitForEvent(ctx, run, func(e *historypb.HistoryEvent) bool {
		return e.GetEventId() == resetPoint
	}, waitTimeout)
	r.Require.NoError(err)
	failure := event.GetWorkflowTaskFailedEventAttributes()
	r.Require.Equal(enumspb.WORKFLOW_TASK_FAILED_CAUSE_RESET_WORKFLOW, failure.GetCause())
	r.Require.Equal(original.GetRunID(), failure.GetBaseRunId())
	r.Require.Equal(run.GetRunID(), failure.GetNewRunId())
	return run
}

func signal(ctx context.Context, r *harness.Runner, run client.WorkflowRun, name string) {
	r.Require.NoError(r.Client.SignalWorkflow(ctx, run.GetID(), run.GetRunID(), name, nil))
}

func finishRun(ctx context.Context, r *harness.Runner, run client.WorkflowRun) int {
	signal(ctx, r, run, "finish")
	var result int
	r.Require.NoError(run.Get(ctx, &result))
	return result
}

func startUpdate(ctx context.Context, r *harness.Runner, run client.WorkflowRun, id string, stage client.WorkflowUpdateStage, delta int, blocked bool) client.WorkflowUpdateHandle {
	handle, err := r.Client.UpdateWorkflow(ctx, client.UpdateWorkflowOptions{
		WorkflowID: run.GetID(), RunID: run.GetRunID(), UpdateID: id, UpdateName: updateName,
		WaitForStage: stage, Args: []interface{}{delta, blocked},
	})
	r.Require.NoError(err)
	return handle
}

func waitForReappliedAcceptance(ctx context.Context, r *harness.Runner, run client.WorkflowRun) client.WorkflowUpdateHandle {
	_, err := r.WaitForEvent(ctx, run, func(e *historypb.HistoryEvent) bool {
		return e.GetWorkflowExecutionUpdateAcceptedEventAttributes().GetProtocolInstanceId() == updateID
	}, waitTimeout)
	r.Require.NoError(err)
	return r.Client.GetWorkflowUpdateHandle(client.GetWorkflowUpdateHandleOptions{
		WorkflowID: run.GetID(), RunID: run.GetRunID(), UpdateID: updateID,
	})
}

func checkUpdateResult(ctx context.Context, r *harness.Runner, handle client.WorkflowUpdateHandle, expected int) {
	var result int
	r.Require.NoError(handle.Get(ctx, &result))
	r.Require.Equal(expected, result)
}

type updateEvents struct {
	admitted, accepted, completed int64
}

func readUpdates(ctx context.Context, r *harness.Runner, run client.WorkflowRun) map[string]updateEvents {
	updates := make(map[string]updateEvents)
	acceptedIDs := make(map[int64]string)
	iter := r.Client.GetWorkflowHistory(ctx, run.GetID(), run.GetRunID(), false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	for iter.HasNext() {
		e, err := iter.Next()
		r.Require.NoError(err)
		switch e.GetEventType() {
		case enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_UPDATE_ADMITTED:
			a := e.GetWorkflowExecutionUpdateAdmittedEventAttributes()
			id := a.GetRequest().GetMeta().GetUpdateId()
			events := updates[id]
			r.Require.Equal(enumspb.UPDATE_ADMITTED_EVENT_ORIGIN_REAPPLY, a.GetOrigin())
			r.Require.Zero(events.admitted, id)
			events.admitted = e.GetEventId()
			updates[id] = events
		case enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_UPDATE_ACCEPTED:
			id := e.GetWorkflowExecutionUpdateAcceptedEventAttributes().GetProtocolInstanceId()
			events := updates[id]
			r.Require.Zero(events.accepted, id)
			events.accepted = e.GetEventId()
			updates[id] = events
			acceptedIDs[events.accepted] = id
		case enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_UPDATE_COMPLETED:
			accepted := e.GetWorkflowExecutionUpdateCompletedEventAttributes().GetAcceptedEventId()
			id, ok := acceptedIDs[accepted]
			r.Require.True(ok, "no acceptance at event %d", accepted)
			events := updates[id]
			r.Require.Zero(events.completed, id)
			events.completed = e.GetEventId()
			updates[id] = events
		case enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_UPDATE_REJECTED:
			r.Require.FailNow("unexpected Update rejection event")
		}
	}
	return updates
}
