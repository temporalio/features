import { Context } from '@temporalio/activity';
import { Feature } from '@temporalio/harness';
import { proxyLocalActivities } from '@temporalio/workflow';

const retryBackoffSeconds = 4;
const activities = proxyLocalActivities<typeof activitiesImpl>({
  scheduleToCloseTimeout: '1 minute',
  localRetryThreshold: '1 second',
  retry: { initialInterval: retryBackoffSeconds * 1000, maximumAttempts: 2 },
});

export async function workflow(): Promise<number> {
  return await activities.failOnce();
}

const activitiesImpl = {
  async failOnce(): Promise<number> {
    const { attempt } = Context.current().info;
    if (attempt === 1) {
      throw new Error('first attempt fails');
    }
    return attempt;
  },
};

export const feature = new Feature({
  workflow,
  activities: activitiesImpl,
  async checkResult(_runner, handle) {
    const attempt = await handle.result();
    if (attempt !== 2) {
      throw new Error(`expected attempt 2, got ${attempt}`);
    }
    const { events } = await handle.fetchHistory();
    const marker = events?.find(
      (e) =>
        e.markerRecordedEventAttributes?.markerName === 'core_local_activity' &&
        e.markerRecordedEventAttributes.failure,
    )?.markerRecordedEventAttributes;
    if (!marker) {
      throw new Error('no local activity failure marker recorded in history');
    }
    const timer = events?.find((e) => {
      const attrs = e.timerStartedEventAttributes;
      return (
        Number(attrs?.startToFireTimeout?.seconds) === retryBackoffSeconds &&
        (attrs?.startToFireTimeout?.nanos ?? 0) === 0 &&
        String(attrs?.workflowTaskCompletedEventId) === String(marker.workflowTaskCompletedEventId)
      );
    });
    if (!timer) {
      throw new Error('no retry backoff timer started in the same workflow task as the failure marker');
    }
    if (!events?.some((e) => String(e.timerFiredEventAttributes?.startedEventId) === String(timer.eventId))) {
      throw new Error('retry backoff timer did not fire');
    }
  },
});
