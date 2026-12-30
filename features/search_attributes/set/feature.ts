import { Feature } from '@temporalio/harness';
import { checkHistoryValues, checkStage, startOptions } from '../common';
import { workflow } from './feature.workflow';

export const feature = new Feature({
  workflow,
  workflowsPath: require.resolve('./feature.workflow'),
  workflowStartOptions: startOptions,
  checkResult: async ({ client }, handle) => {
    await handle.result();
    // 2. Describe; 3. Visibility
    await checkStage(client, handle, 'old', 1);
    // 2. History
    const events = (await handle.fetchHistory()).events ?? [];
    checkHistoryValues(events[0]?.workflowExecutionStartedEventAttributes?.searchAttributes, 'old', 1);
  },
});
