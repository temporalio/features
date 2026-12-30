import * as assert from 'assert';
import { randomUUID } from 'crypto';
import { performance } from 'perf_hooks';
import { setTimeout } from 'timers/promises';
import { Context } from '@temporalio/activity';
import { ActivityExecutionFailedError, CancelledFailure } from '@temporalio/client';
import { Feature } from '@temporalio/harness';

export async function workflow(): Promise<void> {}

const activities = {
  async heartbeatUntilCanceled(): Promise<void> {
    const ctx = Context.current();
    for (;;) {
      ctx.heartbeat('running');
      await ctx.sleep(100);
    }
  },
};

export const feature = new Feature({
  workflow,
  activities,
  alternateRun: async (runner) => {
    // 1. Start the heartbeating standalone activity.
    const handle = await runner.client.activity.start('heartbeatUntilCanceled', {
      id: randomUUID(),
      taskQueue: runner.options.taskQueue,
      startToCloseTimeout: '1 minute',
      heartbeatTimeout: '5 seconds',
      retry: { maximumAttempts: 1 },
    });

    // 2. Wait for a recorded heartbeat from the running activity.
    const deadline = performance.now() + 30_000;
    for (;;) {
      assert.ok(performance.now() < deadline, 'Activity did not record a heartbeat before the deadline');
      const desc = await handle.describe();
      if (desc.status === 'RUNNING' && (desc.totalHeartbeatCount ?? 0) > 0) {
        break;
      }
      await setTimeout(100);
    }

    // 3. Cancel the activity through its handle.
    await handle.cancel('cancel standalone activity');

    // 4. Assert the handle result fails with cancellation.
    await assert.rejects(
      handle.result(),
      (err: unknown) => err instanceof ActivityExecutionFailedError && err.cause instanceof CancelledFailure,
    );

    // 5. Assert the terminal status is Canceled.
    const desc = await handle.describe();
    assert.strictEqual(desc.status, 'CANCELED');
  },
});
