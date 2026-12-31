import { Context } from '@temporalio/activity';
import { Feature } from '@temporalio/harness';
import { proxyLocalActivities } from '@temporalio/workflow';

const retryBackoffSeconds = 4;
const activities = proxyLocalActivities<typeof activitiesImpl>({
  scheduleToCloseTimeout: '1 minute',
  localRetryThreshold: '1 second',
  retry: { initialInterval: retryBackoffSeconds * 1000, maximumAttempts: 2 },
});

export async function workflow(): Promise<string> {
  return await activities.failOnce('retry-input');
}

const activitiesImpl = {
  async failOnce(input: string): Promise<string> {
    const { attempt } = Context.current().info;
    if (attempt === 1) {
      throw new Error('first attempt fails');
    }
    return `${input}:${attempt}`;
  },
};

export const feature = new Feature({
  workflow,
  activities: activitiesImpl,
  async checkResult(_runner, handle) {
    const result = await handle.result();
    if (result !== 'retry-input:2') {
      throw new Error(`expected retry-input:2, got ${result}`);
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
