import * as assert from 'assert';
import { Feature, retry } from '@temporalio/harness';
import { Context } from '@temporalio/activity';
import * as wf from '@temporalio/workflow';
import { ApplicationFailure, CancelledFailure, TimeoutFailure, TimeoutType } from '@temporalio/common';

const startedActivities = new Set<string>();

async function waitForShutdown(): Promise<void> {
  const ctx = Context.current();
  startedActivities.add(ctx.info.activityType);
  try {
    await ctx.cancelled;
  } catch (err) {
    if (!(err instanceof CancelledFailure) || err.message !== 'WORKER_SHUTDOWN') throw err;
  }
}

const activitiesImpl = {
  async cancelSuccess(): Promise<void> {
    await waitForShutdown();
  },
  async cancelFailure(): Promise<void> {
    await waitForShutdown();
    throw new Error('worker is shutting down');
  },
  async cancelIgnore(): Promise<void> {
    startedActivities.add(Context.current().info.activityType);
    // Use a plain setTimeout that doesn't respond to activity cancellation,
    // so the worker must abandon this activity on shutdown.
    await new Promise((resolve) => setTimeout(resolve, 15000));
  },
};

const gracefulActivities = wf.proxyActivities<typeof activitiesImpl>({
  scheduleToCloseTimeout: '30s',
  retry: { maximumAttempts: 1 },
});

const ignoringActivities = wf.proxyActivities<typeof activitiesImpl>({
  // Long enough for a slow pickup, shorter than cancelIgnore's 15s sleep.
  scheduleToCloseTimeout: '10s',
  retry: { maximumAttempts: 1 },
});

export async function workflow(): Promise<string> {
  const [success, failure, ignore] = await Promise.allSettled([
    gracefulActivities.cancelSuccess(),
    gracefulActivities.cancelFailure(),
    ignoringActivities.cancelIgnore(),
  ]);
  if (success.status === 'rejected') throw success.reason;

  if (failure.status === 'fulfilled') throw ApplicationFailure.nonRetryable('cancelFailure unexpectedly succeeded');
  if (
    !(failure.reason instanceof wf.ActivityFailure) ||
    !(failure.reason.cause instanceof ApplicationFailure) ||
    !failure.reason.cause.message.includes('worker is shutting down')
  ) {
    throw failure.reason;
  }

  if (ignore.status === 'fulfilled') throw ApplicationFailure.nonRetryable('cancelIgnore unexpectedly succeeded');
  if (
    !(ignore.reason instanceof wf.ActivityFailure) ||
    !(ignore.reason.cause instanceof TimeoutFailure) ||
    ignore.reason.cause.timeoutType !== TimeoutType.SCHEDULE_TO_CLOSE
  ) {
    throw ignore.reason;
  }

  return 'done';
}

export const feature = new Feature({
  workflow,
  activities: activitiesImpl,
  workerOptions: { shutdownGraceTime: '1s' },
  alternateRun: async (runner) => {
    startedActivities.clear();
    const handle = await runner.executeSingleParameterlessWorkflow();
    assert.ok(
      await retry(async () => startedActivities.size === 3, 200, 50),
      'Activities did not all start before shutdown',
    );

    runner.worker.shutdown();
    await runner.workerRunPromise;

    await runner.restartWorker();
    return await Promise.race([runner.workerRunPromise, runner.checkWorkflowResults(handle)]);
  },
  async checkResult(runner, handle) {
    assert.equal(await handle.result(), 'done');
  },
});
