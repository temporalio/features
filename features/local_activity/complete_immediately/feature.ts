import { Feature } from '@temporalio/harness';
import { proxyLocalActivities } from '@temporalio/workflow';

const activities = proxyLocalActivities<typeof activitiesImpl>({
  startToCloseTimeout: '1 minute',
});

export async function workflow(): Promise<string> {
  return await activities.echo();
}

const activitiesImpl = {
  async echo(): Promise<string> {
    return 'echo';
  },
};

export const feature = new Feature({
  workflow,
  activities: activitiesImpl,
  async checkResult(_runner, handle) {
    const result = await handle.result();
    if (result !== 'echo') {
      throw new Error(`expected echo, got ${result}`);
    }
    const { events } = await handle.fetchHistory();
    const firstCompleted = events?.find((event) => event.workflowTaskCompletedEventAttributes);
    if (firstCompleted?.eventId == null) {
      throw new Error('no completed workflow task recorded in history');
    }
    const marker = events?.find(
      (event) => event.markerRecordedEventAttributes?.markerName === 'core_local_activity',
    )?.markerRecordedEventAttributes;
    if (!marker) {
      throw new Error('no local activity marker recorded in history');
    }
    if (String(marker.workflowTaskCompletedEventId) !== String(firstCompleted.eventId)) {
      throw new Error('local activity marker was not recorded by the first completed workflow task');
    }
  },
});
