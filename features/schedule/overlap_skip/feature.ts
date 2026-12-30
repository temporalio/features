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
    // 1. Create a paused SKIP schedule with a blocking workflow.
    const handle = await runner.client.schedule.create({
      scheduleId: randomUUID(),
      spec: { intervals: [{ every: '1h' }] },
      action: { type: 'startWorkflow', workflowType: workflow, taskQueue: runner.options.taskQueue },
      policies: { overlap: ScheduleOverlapPolicy.SKIP },
      state: { paused: true },
    });

    async function waitFor(running: number, skipped: number): Promise<ScheduleDescription['info']> {
      let info: ScheduleDescription['info'] | undefined;
      assert.ok(
        await retry(
          async () => {
            const { info: current } = await handle.describe();
            if (
              current.runningActions.length !== running ||
              current.numActionsTaken !== 1 ||
              current.numActionsSkippedOverlap !== skipped
            ) {
              return false;
            }
            info = current;
            return true;
          },
          100,
          100,
        ),
        `expected ${running} running and ${skipped} skipped actions`,
      );
      return info!;
    }

    try {
      // 2. Trigger once and verify one action is running.
      await handle.trigger(ScheduleOverlapPolicy.SKIP);
      await waitFor(1, 0);

      // 3. Trigger again while the first action is running and verify the trigger is skipped due to overlap.
      await handle.trigger(ScheduleOverlapPolicy.SKIP);
      const execution = (await waitFor(1, 1)).runningActions[0].workflow;

      // 4. Unblock the workflow and verify one action was taken and one was skipped due to overlap.
      const workflowHandle = runner.client.workflow.getHandle(execution.workflowId, execution.firstExecutionRunId);
      await workflowHandle.signal(unblock);
      await workflowHandle.result();

      await waitFor(0, 1);
    } finally {
      await handle.delete();
    }
  },
});
