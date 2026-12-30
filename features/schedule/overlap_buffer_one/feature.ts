import * as assert from 'assert';
import { randomUUID } from 'crypto';
import { type ScheduleDescription, ScheduleOverlapPolicy } from '@temporalio/client';
import { Feature, retry } from '@temporalio/harness';
import * as wf from '@temporalio/workflow';

const unblock = wf.defineSignal('unblock');

export async function workflow(): Promise<void> {
  let unblocked = false;
  wf.setHandler(unblock, () => {
    unblocked = true;
  });
  await wf.condition(() => unblocked);
}

export const feature = new Feature({
  workflow,
  alternateRun: async (runner) => {
    // 1. Create a paused BUFFER_ONE schedule with a blocking workflow.
    const handle = await runner.client.schedule.create({
      scheduleId: randomUUID(),
      spec: { intervals: [{ every: '1h' }] },
      action: { type: 'startWorkflow', workflowType: workflow, taskQueue: runner.options.taskQueue },
      policies: { overlap: ScheduleOverlapPolicy.BUFFER_ONE },
      state: { paused: true },
    });

    async function waitFor(
      running: number,
      actions: number,
      buffered: number,
      skipped: number,
    ): Promise<ScheduleDescription['info']> {
      let info: ScheduleDescription['info'] | undefined;
      await retry(
        async () => {
          const { info: current, raw } = await handle.describe();
          if (
            current.runningActions.length !== running ||
            current.numActionsTaken !== actions ||
            Number(raw.info?.bufferSize ?? 0) !== buffered ||
            current.numActionsSkippedOverlap !== skipped
          ) {
            return false;
          }
          info = current;
          return true;
        },
        100,
        100,
      );
      assert.ok(
        info,
        `expected ${running} running, ${actions} taken, ${buffered} buffered, and ${skipped} skipped actions`,
      );
      return info;
    }

    async function unblockWorkflow(workflowId: string, runId: string): Promise<void> {
      const workflowHandle = runner.client.workflow.getHandle(workflowId, runId);
      await workflowHandle.signal(unblock);
      await workflowHandle.result();
    }

    try {
      // 2. Trigger once and verify one action is running.
      await handle.trigger(ScheduleOverlapPolicy.BUFFER_ONE);
      await waitFor(1, 1, 0, 0);

      // 3. Trigger twice more while the first action is running.
      //    Verify one is buffered and one is skipped due to overlap.
      await handle.trigger(ScheduleOverlapPolicy.BUFFER_ONE);
      await waitFor(1, 1, 1, 0);

      await handle.trigger(ScheduleOverlapPolicy.BUFFER_ONE);
      const first = (await waitFor(1, 1, 1, 1)).runningActions[0].workflow;

      // 4. Unblock the first workflow, verify the buffered action starts a new run, then unblock it.
      //    Verify two actions were taken, none are buffered, and one was skipped due to overlap.
      await unblockWorkflow(first.workflowId, first.firstExecutionRunId);

      const second = (await waitFor(1, 2, 0, 1)).runningActions[0].workflow;
      assert.notStrictEqual(first.firstExecutionRunId, second.firstExecutionRunId);

      await unblockWorkflow(second.workflowId, second.firstExecutionRunId);

      await waitFor(0, 2, 0, 1);
    } finally {
      await handle.delete();
    }
  },
});
