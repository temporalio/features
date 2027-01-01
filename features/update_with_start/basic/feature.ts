import * as assert from 'assert';
import { randomUUID } from 'crypto';
import {
  WithStartWorkflowOperation,
  WorkflowExecutionAlreadyStartedError,
  WorkflowUpdateFailedError,
} from '@temporalio/client';
import { ApplicationFailure, WorkflowIdConflictPolicy } from '@temporalio/common';
import { Feature } from '@temporalio/harness';
import * as wf from '@temporalio/workflow';

interface AddResult {
  value: string;
  runId: string;
}

const addUpdate = wf.defineUpdate<AddResult, [number]>('add');
const finishSignal = wf.defineSignal('finish');

export async function workflow(initial: string): Promise<string> {
  const state = initial;
  let counter = 0;
  let finished = false;

  wf.setHandler(
    addUpdate,
    (delta: number) => {
      counter += delta;
      return { value: `${state}:${counter}`, runId: wf.workflowInfo().runId };
    },
    {
      validator: (delta: number) => {
        if (delta < 0) {
          throw ApplicationFailure.create({
            message: `delta must be non-negative: ${delta}`,
            type: 'InvalidDelta',
          });
        }
      },
    },
  );

  wf.setHandler(finishSignal, () => {
    finished = true;
  });

  await wf.condition(() => finished);
  return `${state}:${counter}`;
}

export const feature = new Feature({
  workflow,
  execute: async (runner) => {
    const wfId = `update-with-start-${randomUUID()}`;

    // 1. New run
    const startOp1 = new WithStartWorkflowOperation(workflow, {
      workflowId: wfId,
      taskQueue: runner.options.taskQueue,
      workflowExecutionTimeout: '1 minute',
      workflowIdConflictPolicy: WorkflowIdConflictPolicy.USE_EXISTING,
      args: ['start-1'],
    });
    const res1 = await runner.client.workflow.executeUpdateWithStart(addUpdate, {
      args: [1],
      startWorkflowOperation: startOp1,
    });
    assert.equal(res1.value, 'start-1:1');
    assert.ok(res1.runId, 'expected non-empty run ID');
    const run1 = await startOp1.workflowHandle();
    assert.equal(run1.workflowId, wfId);

    // 2. USE_EXISTING attaches to existing run without applying replacement start input
    const startOp2 = new WithStartWorkflowOperation(workflow, {
      workflowId: wfId,
      taskQueue: runner.options.taskQueue,
      workflowExecutionTimeout: '1 minute',
      workflowIdConflictPolicy: WorkflowIdConflictPolicy.USE_EXISTING,
      args: ['start-replacement'],
    });
    const res2 = await runner.client.workflow.executeUpdateWithStart(addUpdate, {
      args: [2],
      startWorkflowOperation: startOp2,
    });
    assert.equal(res2.value, 'start-1:3');
    assert.equal(res2.runId, res1.runId);

    // 3. FAIL fails on already-running workflow and leaves it untouched
    const startOpFail = new WithStartWorkflowOperation(workflow, {
      workflowId: wfId,
      taskQueue: runner.options.taskQueue,
      workflowExecutionTimeout: '1 minute',
      workflowIdConflictPolicy: WorkflowIdConflictPolicy.FAIL,
      args: ['start-fail'],
    });
    await assert.rejects(
      runner.client.workflow.executeUpdateWithStart(addUpdate, {
        args: [10],
        startWorkflowOperation: startOpFail,
      }),
      WorkflowExecutionAlreadyStartedError,
    );
    await assert.rejects(startOpFail.workflowHandle(), WorkflowExecutionAlreadyStartedError);

    // 4. Duplicate Update ID applies the state change only once
    const dedupeUpdateId = 'update-with-start-dedupe';
    for (let i = 0; i < 2; i++) {
      const startOpDedupe = new WithStartWorkflowOperation(workflow, {
        workflowId: wfId,
        taskQueue: runner.options.taskQueue,
        workflowExecutionTimeout: '1 minute',
        workflowIdConflictPolicy: WorkflowIdConflictPolicy.USE_EXISTING,
        args: ['start-dedupe'],
      });
      const resDedupe = await runner.client.workflow.executeUpdateWithStart(addUpdate, {
        updateId: dedupeUpdateId,
        args: [5],
        startWorkflowOperation: startOpDedupe,
      });
      assert.equal(resDedupe.value, 'start-1:8');
      assert.equal(resDedupe.runId, res1.runId);
    }

    // 5. Validator rejection returns an error and records no WorkflowExecutionUpdateAccepted event
    const rejectWfId = `update-with-start-reject-${randomUUID()}`;
    const startOpReject = new WithStartWorkflowOperation(workflow, {
      workflowId: rejectWfId,
      taskQueue: runner.options.taskQueue,
      workflowExecutionTimeout: '1 minute',
      workflowIdConflictPolicy: WorkflowIdConflictPolicy.FAIL,
      args: ['start-reject'],
    });
    await assert.rejects(
      runner.client.workflow.executeUpdateWithStart(addUpdate, {
        args: [-1],
        startWorkflowOperation: startOpReject,
      }),
      (err: unknown) => {
        assert.ok(err instanceof WorkflowUpdateFailedError);
        assert.ok(err.cause instanceof ApplicationFailure);
        assert.equal(err.cause.type, 'InvalidDelta');
        return true;
      },
    );

    const rejectRun = await startOpReject.workflowHandle();
    await rejectRun.signal(finishSignal);
    assert.equal(await rejectRun.result(), 'start-reject:0');

    const rejectHistory = await rejectRun.fetchHistory();
    for (const ev of rejectHistory.events ?? []) {
      assert.ok(!ev.workflowExecutionUpdateAcceptedEventAttributes, 'expected no update accepted event');
      assert.ok(!ev.workflowExecutionUpdateRejectedEventAttributes, 'expected no update rejected event');
    }

    // Finish wf-1
    await run1.signal(finishSignal);
    return Object.assign(run1, { firstExecutionRunId: res1.runId });
  },
  checkResult: async (runner, handle) => {
    const result = await runner.waitForRunResult(handle);
    assert.equal(result, 'start-1:8');

    const history = await handle.fetchHistory();
    let completedUpdates = 0;
    for (const ev of history.events ?? []) {
      assert.ok(!ev.workflowExecutionUpdateRejectedEventAttributes, 'expected no update rejected event');
      if (ev.workflowExecutionUpdateCompletedEventAttributes) {
        completedUpdates += 1;
      }
    }
    assert.equal(completedUpdates, 3);
  },
});
