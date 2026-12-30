import * as assert from 'node:assert/strict';
import { Feature } from '@temporalio/harness';
import { checkHistoryValues, checkStage, startOptions } from '../common';
import { change, finish, workflow } from './feature.workflow';

export const feature = new Feature({
  workflow,
  workflowsPath: require.resolve('./feature.workflow'),
  workflowStartOptions: startOptions,
  checkResult: async ({ client }, handle) => {
    await checkStage(client, handle, 'old', 1);
    // 1. Overwrite
    await handle.executeUpdate(change, { args: [false] });
    await checkStage(client, handle, 'new', 1);
    // 2. Unset while running
    await handle.executeUpdate(change, { args: [true] });
    await checkStage(client, handle);
    // Signal only after Visibility shows both keys unset on the running execution.
    await handle.signal(finish);
    await handle.result();
    // 3. History
    const events = (await handle.fetchHistory()).events ?? [];
    checkHistoryValues(events[0]?.workflowExecutionStartedEventAttributes?.searchAttributes, 'old', 1);
    const updates = events.flatMap(({ upsertWorkflowSearchAttributesEventAttributes: attrs }) =>
      attrs ? [attrs] : [],
    );
    assert.equal(updates.length, 2);
    checkHistoryValues(updates[0].searchAttributes, 'new');
    checkHistoryValues(updates[1].searchAttributes, null, null);
  },
});
