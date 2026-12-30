import { strict as assert } from 'assert';
import { WorkflowHandle, WorkflowUpdateFailedError, WorkflowUpdateStage } from '@temporalio/client';
import { ApplicationFailure } from '@temporalio/common';
import { Feature } from '@temporalio/harness';
import { temporal } from '@temporalio/proto';
import * as wf from '@temporalio/workflow';

const add = wf.defineUpdate<number, [number, boolean]>('add');
const enable = wf.defineSignal('enable');
const enabledQuery = wf.defineQuery<boolean>('enabled');
const release = wf.defineSignal('release');
const finish = wf.defineSignal('finish');
const updateId = 'test-update';
const rejectedId = 'rejected-on-original';
const followUpId = 'follow-up';

type HistoryEvent = temporal.api.history.v1.IHistoryEvent;
type Handle = WorkflowHandle<typeof workflow>;

export async function workflow(): Promise<number> {
  let count = 0;
  let enabled = false;
  let released = false;
  let finished = false;
  wf.setHandler(enable, () => {
    enabled = true;
  });
  wf.setHandler(enabledQuery, () => enabled);
  wf.setHandler(release, () => {
    released = true;
  });
  wf.setHandler(finish, () => {
    finished = true;
  });
  wf.setHandler(
    add,
    async (delta, blocked) => {
      if (blocked) await wf.condition(() => released);
      return (count += delta);
    },
    {
      validator: (delta: number, _blocked: boolean) => {
        if (delta === 0 || (delta < 0 && !enabled)) {
          throw ApplicationFailure.nonRetryable('invalid delta', 'InvalidDelta');
        }
      },
    },
  );
  await wf.condition(() => finished);
  return count;
}

export const feature = new Feature({
  workflow,
  checkResult: async (runner, first) => {
    // 1. Reapplied and accepted (delta 2)
    // 2. Reapplied and rejected (delta -2)
    // 3. Reset before Update completion (delta 3)
    for (const delta of [2, -2, 3]) {
      const reject = delta < 0;
      const blocked = delta === 3;
      const started = delta === 2 ? first : await runner.executeSingleParameterlessWorkflow();
      const workflowId = started.workflowId;
      const originalId = started.firstExecutionRunId;
      const original = runner.client.workflow.getHandle<typeof workflow>(workflowId, originalId);
      const boundary = (await waitForEvent(original, (e) => !!e.workflowTaskCompletedEventAttributes)).eventId;
      assert.ok(boundary);
      // 2. Enable Update A on the original run.
      if (reject) {
        await original.signal(enable);
        await waitUntil(() => original.query(enabledQuery), 'enable signal was not processed');
      }
      // 3. Wait for acceptance without completing the Update.
      if (blocked) {
        await original.startUpdate(add, { args: [delta, true], updateId, waitForStage: WorkflowUpdateStage.ACCEPTED });
      } else {
        assert.equal(await original.executeUpdate(add, { args: [delta, false], updateId }), delta);
      }
      // 2. Verify that the original run rejects Update B.
      if (reject) {
        await assert.rejects(
          () => original.executeUpdate(add, { args: [0, false], updateId: rejectedId }),
          (err: unknown) =>
            err instanceof WorkflowUpdateFailedError &&
            err.cause instanceof ApplicationFailure &&
            err.cause.type === 'InvalidDelta',
        );
      }
      await checkHistory(original, !blocked, false);
      const reset = await runner.client.workflowService.resetWorkflowExecution({
        namespace: runner.client.options.namespace,
        workflowExecution: { workflowId, runId: originalId },
        reason: 'verify Update reapplication',
        requestId: `reset-${workflowId}`,
        workflowTaskFinishEventId: boundary,
        // 2. Exclude the enable signal so the reset run rejects Update A.
        resetReapplyExcludeTypes: reject
          ? [temporal.api.enums.v1.ResetReapplyExcludeType.RESET_REAPPLY_EXCLUDE_TYPE_SIGNAL]
          : [],
      });
      assert.ok(reset.runId);
      assert.notEqual(reset.runId, originalId);
      const handle = runner.client.workflow.getHandle<typeof workflow>(workflowId, reset.runId, { followRuns: false });
      const marker = { boundary: Number(boundary), originalId, resetId: reset.runId };
      const followUp = !reject && !blocked;
      let expected = reject ? 0 : delta;
      if (!reject) {
        await waitForEvent(
          handle,
          (e) => e.workflowExecutionUpdateAcceptedEventAttributes?.protocolInstanceId === updateId,
        );
        // 3. Verify the Update is still pending before releasing it on the reset run.
        if (blocked) {
          await checkHistory(handle, false, false, marker);
          await handle.signal(release);
        }
        assert.equal(await handle.getUpdateHandle<number>(updateId).result(), delta);
      }
      // 1. Send a fresh Update after the reapplied Update completes.
      if (followUp) {
        expected += 5;
        assert.equal(await handle.executeUpdate(add, { args: [5, false], updateId: followUpId }), expected);
      }
      await handle.signal(finish);
      assert.equal(await handle.result(), expected);
      await checkHistory(handle, !reject, reject, marker, followUp);
    }
  },
});

async function waitUntil<T>(predicate: () => Promise<T | undefined>, message: string): Promise<T> {
  const deadline = Date.now() + 30_000;
  do {
    const result = await predicate();
    if (result) return result;
    await new Promise<void>((resolve) => setTimeout(resolve, 100));
  } while (Date.now() < deadline);
  throw new Error(message);
}

function waitForEvent(handle: Handle, predicate: (event: HistoryEvent) => boolean): Promise<HistoryEvent> {
  return waitUntil(
    async () => (await handle.fetchHistory()).events?.find(predicate),
    'expected history event was not recorded',
  );
}

async function checkHistory(
  handle: Handle,
  completed: boolean,
  rejected: boolean,
  marker?: { boundary: number; originalId: string; resetId: string },
  followUp = false,
): Promise<void> {
  let reset = 0;
  let admitted = 0;
  let accepted = 0;
  let completion = 0;
  let followUpAccepted = 0;
  let followUpCompleted = 0;
  for (const event of (await handle.fetchHistory()).events ?? []) {
    const id = Number(event.eventId);
    if (marker && id === marker.boundary) {
      const a = event.workflowTaskFailedEventAttributes;
      assert.equal(a?.cause, temporal.api.enums.v1.WorkflowTaskFailedCause.WORKFLOW_TASK_FAILED_CAUSE_RESET_WORKFLOW);
      assert.equal(a?.baseRunId, marker.originalId);
      assert.equal(a?.newRunId, marker.resetId);
      reset = id;
    }
    const admission = event.workflowExecutionUpdateAdmittedEventAttributes;
    if (admission) {
      assert.equal(admission.request?.meta?.updateId, updateId);
      assert.equal(
        admission.origin,
        temporal.api.enums.v1.UpdateAdmittedEventOrigin.UPDATE_ADMITTED_EVENT_ORIGIN_REAPPLY,
      );
      assert.equal(admitted, 0);
      admitted = id;
    }
    const acceptance = event.workflowExecutionUpdateAcceptedEventAttributes;
    if (acceptance) {
      if (acceptance.protocolInstanceId === followUpId) {
        assert.ok(followUp);
        assert.equal(followUpAccepted, 0);
        followUpAccepted = id;
        continue;
      }
      assert.equal(acceptance.protocolInstanceId, updateId);
      assert.equal(accepted, 0);
      accepted = id;
    }
    const outcome = event.workflowExecutionUpdateCompletedEventAttributes;
    if (outcome) {
      if (followUpAccepted && Number(outcome.acceptedEventId) === followUpAccepted) {
        assert.equal(followUpCompleted, 0);
        followUpCompleted = id;
        continue;
      }
      assert.equal(Number(outcome.acceptedEventId), accepted);
      assert.equal(completion, 0);
      completion = id;
    }
    assert.ok(!event.workflowExecutionUpdateRejectedEventAttributes, 'unexpected Update rejection event');
  }
  assert.equal(reset, marker?.boundary ?? 0);
  assert.ok(marker ? admitted > reset : admitted === 0, 'unexpected admission history');
  assert.ok(rejected ? accepted === 0 : accepted > admitted, 'unexpected acceptance history');
  assert.ok(completed ? completion > accepted : completion === 0, 'unexpected completion history');
  if (followUp) {
    assert.ok(followUpAccepted > completion && followUpCompleted > followUpAccepted);
  }
}
