import { Context } from '@temporalio/activity';
import { ActivityFailure, CancelledFailure } from '@temporalio/common';
import { Feature, getClient } from '@temporalio/harness';
import * as wf from '@temporalio/workflow';

const startedSignal = wf.defineSignal('activity-started');
const cancelledSignal = wf.defineSignal('activity-cancelled');
const activities = wf.proxyLocalActivities<typeof activitiesImpl>({
  scheduleToCloseTimeout: '45 seconds',
  retry: { maximumAttempts: 1 },
  cancellationType: wf.ActivityCancellationType.TRY_CANCEL,
});

export async function workflow(): Promise<string> {
  let started = false;
  let cancelled = false;
  wf.setHandler(startedSignal, () => {
    started = true;
  });
  wf.setHandler(cancelledSignal, () => {
    cancelled = true;
  });
  const scope = new wf.CancellationScope();
  const execution = scope.run(() => activities.cancellableActivity());
  await wf.condition(() => started);
  scope.cancel();
  try {
    await execution;
    throw wf.ApplicationFailure.nonRetryable('expected local activity cancellation');
  } catch (error) {
    if (!(error instanceof ActivityFailure) || !(error.cause instanceof CancelledFailure)) {
      throw error;
    }
  }
  await wf.condition(() => cancelled);
  return 'cancelled';
}

const activitiesImpl = {
  async cancellableActivity(): Promise<void> {
    const ctx = Context.current();
    const { workflowId, runId } = ctx.info.workflowExecution!;
    const handle = getClient().workflow.getHandle(workflowId, runId);
    await handle.signal(startedSignal);
    try {
      await ctx.cancelled;
    } catch (error) {
      if (!(error instanceof CancelledFailure)) {
        throw error;
      }
    }
    await handle.signal(cancelledSignal);
    await handle.result();
  },
};

export const feature = new Feature({
  workflow,
  activities: activitiesImpl,
  async checkResult(_runner, handle) {
    if ((await handle.result()) !== 'cancelled') {
      throw new Error('expected cancelled local activity result');
    }
    const { events } = await handle.fetchHistory();
    if (events?.some((event) => event.activityTaskCancelRequestedEventAttributes)) {
      throw new Error('unexpected server-side activity cancellation');
    }
    if (
      !events?.some((event) => {
        const marker = event.markerRecordedEventAttributes;
        return marker?.markerName === 'core_local_activity' && marker.failure?.canceledFailureInfo;
      })
    ) {
      throw new Error('no cancelled local activity marker recorded in history');
    }
  },
});
