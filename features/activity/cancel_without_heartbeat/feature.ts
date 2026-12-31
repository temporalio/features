import { Context } from '@temporalio/activity';
import { ActivityFailure, ApplicationFailure, CancelledFailure } from '@temporalio/common';
import { Feature } from '@temporalio/harness';
import * as wf from '@temporalio/workflow';

const activityStarted = wf.defineSignal('activity-started');
const activityCanceled = wf.defineSignal('activity-canceled');

const activities = wf.proxyActivities<typeof activitiesImpl>({
  startToCloseTimeout: '30 seconds',
  retry: { maximumAttempts: 1 },
  allowEagerDispatch: false,
  cancellationType: wf.ActivityCancellationType.WAIT_CANCELLATION_COMPLETED,
});

export async function workflow(): Promise<void> {
  let started = false;
  let canceled = false;
  wf.setHandler(activityStarted, () => {
    started = true;
  });
  wf.setHandler(activityCanceled, () => {
    canceled = true;
  });

  const scope = new wf.CancellationScope();
  const result = scope.run(activities.waitForCancellation);
  await wf.condition(() => started);
  scope.cancel();
  try {
    await result;
    throw ApplicationFailure.nonRetryable('Expected activity cancellation error');
  } catch (err) {
    if (!(err instanceof ActivityFailure) || !(err.cause instanceof CancelledFailure)) {
      throw err;
    }
  }
  if (!(await wf.condition(() => canceled, '5 seconds'))) {
    throw ApplicationFailure.nonRetryable('Activity did not acknowledge cancellation');
  }
}

const activitiesImpl = {
  async waitForCancellation(): Promise<void> {
    const context = Context.current();
    const { workflowId, runId } = context.info.workflowExecution!;
    const handle = context.client.workflow.getHandle(workflowId, runId);
    await handle.signal(activityStarted);
    try {
      await context.cancelled;
    } catch (err) {
      const details = context.cancellationDetails;
      if (!(err instanceof CancelledFailure) || !details?.cancelRequested || details.timedOut) {
        throw ApplicationFailure.nonRetryable('Expected a cancellation request, not a timeout', undefined, details);
      }
      await handle.signal(activityCanceled);
      throw err;
    }
  },
};

export const feature = new Feature({
  workflow,
  activities: activitiesImpl,
  runtimeOptions: { workerHeartbeatInterval: '1s' },
});
