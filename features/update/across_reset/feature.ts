import { strict as assert } from 'assert';
import {
  WorkflowHandle,
  WorkflowHandleWithFirstExecutionRunId,
  WorkflowUpdateFailedError,
  WorkflowUpdateStage,
} from '@temporalio/client';
import { ApplicationFailure, UntypedActivities } from '@temporalio/common';
import { Feature, Runner } from '@temporalio/harness';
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
    await reappliedAndAccepted(runner, first);
    await reappliedAndRejected(runner);
    await resetBeforeCompletion(runner);
  },
});

type ResetRunner = Runner<typeof workflow, UntypedActivities>;
type StartedRun = { original: Handle; originalId: string; boundary: NonNullable<HistoryEvent['eventId']> };

async function reappliedAndAccepted(runner: ResetRunner, first: WorkflowHandleWithFirstExecutionRunId): Promise<void> {
  const started = await startRun(runner, first);
  const { original, boundary } = started;
  assert.equal(await original.executeUpdate(add, { args: [2, false], updateId }), 2);

  // Reset to before the original Update, then wait for it without resending it.
  const reset = await resetRun(runner, started);
  await waitForAcceptance(reset);
  assert.equal(await reset.getUpdateHandle<number>(updateId).result(), 2);
  assert.equal(await reset.executeUpdate(add, { args: [5, false], updateId: followUpId }), 7);
  assert.equal(await finishRun(reset), 7);

  // History distinguishes the reapplied Update from the fresh one and proves their order.
  const updates = await readUpdates(reset);
  assert.equal(updates.size, 2);
  const reapplied = updates.get(updateId);
  const fresh = updates.get(followUpId);
  assert.ok(reapplied && fresh);
  assert.ok(Number(boundary) < reapplied.admitted && reapplied.admitted < reapplied.accepted);
  assert.ok(reapplied.accepted < reapplied.completed);
  assert.equal(fresh.admitted, 0);
  assert.ok(reapplied.completed < fresh.accepted && fresh.accepted < fresh.completed);
}

async function reappliedAndRejected(runner: ResetRunner): Promise<void> {
  // On the original run, the signal allows Update A to complete but does not allow Update B.
  const started = await startRun(runner);
  const { original, boundary } = started;
  await original.signal(enable);
  await waitUntil(() => original.query(enabledQuery), 'enable signal was not processed');
  assert.equal(await original.executeUpdate(add, { args: [-2, false], updateId }), -2);
  await assert.rejects(
    () => original.executeUpdate(add, { args: [0, false], updateId: rejectedId }),
    (err: unknown) =>
      err instanceof WorkflowUpdateFailedError &&
      err.cause instanceof ApplicationFailure &&
      err.cause.type === 'InvalidDelta',
  );
  const originalUpdates = await readUpdates(original);
  assert.equal(originalUpdates.size, 1);
  const updateA = originalUpdates.get(updateId);
  assert.ok(updateA);
  assert.equal(updateA.admitted, 0);
  assert.ok(Number(boundary) < updateA.accepted && updateA.accepted < updateA.completed);

  // Exclude the signal from reapplication so Update A is invalid on the reset run.
  const reset = await resetRun(
    runner,
    started,
    temporal.api.enums.v1.ResetReapplyExcludeType.RESET_REAPPLY_EXCLUDE_TYPE_SIGNAL,
  );
  assert.equal(await finishRun(reset), 0);

  // Check the closed run: A was readmitted but never accepted or completed, and B is absent.
  const updates = await readUpdates(reset);
  assert.equal(updates.size, 1);
  const reapplied = updates.get(updateId);
  assert.ok(reapplied && reapplied.admitted > Number(boundary));
  assert.equal(reapplied.accepted, 0);
  assert.equal(reapplied.completed, 0);
}

async function resetBeforeCompletion(runner: ResetRunner): Promise<void> {
  // Leave the Update accepted but incomplete on the original run.
  const started = await startRun(runner);
  const { original, boundary } = started;
  await original.startUpdate(add, { args: [3, true], updateId, waitForStage: WorkflowUpdateStage.ACCEPTED });
  const originalUpdates = await readUpdates(original);
  assert.equal(originalUpdates.size, 1);
  const inFlight = originalUpdates.get(updateId);
  assert.ok(inFlight && inFlight.accepted > Number(boundary));
  assert.equal(inFlight.admitted, 0);
  assert.equal(inFlight.completed, 0);

  // The same Update must still be incomplete after acceptance on the reset run.
  const reset = await resetRun(runner, started);
  await waitForAcceptance(reset);
  const reapplied = (await readUpdates(reset)).get(updateId);
  assert.ok(reapplied && Number(boundary) < reapplied.admitted && reapplied.admitted < reapplied.accepted);
  assert.equal(reapplied.completed, 0);

  // Release only the reset run and verify that the Update changes state once.
  await reset.signal(release);
  assert.equal(await reset.getUpdateHandle<number>(updateId).result(), 3);
  assert.equal(await finishRun(reset), 3);
  const updates = await readUpdates(reset);
  assert.equal(updates.size, 1);
  const completed = updates.get(updateId);
  assert.ok(completed && completed.completed > reapplied.accepted);
}

async function startRun(runner: ResetRunner, started?: WorkflowHandleWithFirstExecutionRunId): Promise<StartedRun> {
  const { workflowId, firstExecutionRunId } = started ?? (await runner.executeSingleParameterlessWorkflow());
  const original = runner.client.workflow.getHandle<typeof workflow>(workflowId, firstExecutionRunId);
  const event = await waitForEvent(original, (e) => !!e.workflowTaskCompletedEventAttributes);
  assert.ok(event.eventId);
  return { original, originalId: firstExecutionRunId, boundary: event.eventId };
}

async function resetRun(
  runner: ResetRunner,
  { original, originalId, boundary }: StartedRun,
  ...excludes: temporal.api.enums.v1.ResetReapplyExcludeType[]
): Promise<Handle> {
  const { workflowId } = original;
  const reset = await runner.client.workflowService.resetWorkflowExecution({
    namespace: runner.client.options.namespace,
    workflowExecution: { workflowId, runId: originalId },
    reason: 'verify Update reapplication',
    requestId: `reset-${workflowId}`,
    workflowTaskFinishEventId: boundary,
    resetReapplyExcludeTypes: excludes,
  });
  assert.ok(reset.runId);
  assert.notEqual(reset.runId, originalId);
  const run = runner.client.workflow.getHandle<typeof workflow>(workflowId, reset.runId, { followRuns: false });
  const event = await waitForEvent(run, (e) => Number(e.eventId) === Number(boundary));
  const failure = event.workflowTaskFailedEventAttributes;
  assert.equal(failure?.cause, temporal.api.enums.v1.WorkflowTaskFailedCause.WORKFLOW_TASK_FAILED_CAUSE_RESET_WORKFLOW);
  assert.equal(failure?.baseRunId, originalId);
  assert.equal(failure?.newRunId, reset.runId);
  return run;
}

async function finishRun(run: Handle): Promise<number> {
  await run.signal(finish);
  return await run.result();
}

function waitForAcceptance(run: Handle): Promise<HistoryEvent> {
  return waitForEvent(run, (e) => e.workflowExecutionUpdateAcceptedEventAttributes?.protocolInstanceId === updateId);
}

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

type UpdateEvents = { admitted: number; accepted: number; completed: number };

async function readUpdates(handle: Handle): Promise<Map<string, UpdateEvents>> {
  const updates = new Map<string, UpdateEvents>();
  const accepted = new Map<number, UpdateEvents>();
  function eventsFor(id: string): UpdateEvents {
    const existing = updates.get(id);
    if (existing) return existing;
    const events = { admitted: 0, accepted: 0, completed: 0 };
    updates.set(id, events);
    return events;
  }
  for (const event of (await handle.fetchHistory()).events ?? []) {
    const id = Number(event.eventId);
    const admission = event.workflowExecutionUpdateAdmittedEventAttributes;
    if (admission) {
      assert.equal(
        admission.origin,
        temporal.api.enums.v1.UpdateAdmittedEventOrigin.UPDATE_ADMITTED_EVENT_ORIGIN_REAPPLY,
      );
      assert.ok(admission.request?.meta?.updateId);
      const events = eventsFor(admission.request.meta.updateId);
      assert.equal(events.admitted, 0);
      events.admitted = id;
    }
    const acceptance = event.workflowExecutionUpdateAcceptedEventAttributes;
    if (acceptance) {
      assert.ok(acceptance.protocolInstanceId);
      const events = eventsFor(acceptance.protocolInstanceId);
      assert.equal(events.accepted, 0);
      events.accepted = id;
      accepted.set(id, events);
    }
    const completion = event.workflowExecutionUpdateCompletedEventAttributes;
    if (completion) {
      const events = accepted.get(Number(completion.acceptedEventId));
      assert.ok(events);
      assert.equal(events.completed, 0);
      events.completed = id;
    }
    assert.ok(!event.workflowExecutionUpdateRejectedEventAttributes, 'unexpected Update rejection event');
  }
  return updates;
}
