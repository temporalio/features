import * as wf from '@temporalio/workflow';
import { checkWorkflowValues, keyword, number } from '../workflow';

export const change = wf.defineUpdate<void, [boolean]>('change');
export const finish = wf.defineSignal('finish');

export async function workflow(): Promise<void> {
  checkWorkflowValues('old', 1);
  let finished = false;
  wf.setHandler(change, (unset) => {
    if (unset) {
      // 2. Unset
      wf.upsertSearchAttributes([
        { key: keyword, value: null },
        { key: number, value: null },
      ]);
      checkWorkflowValues();
    } else {
      // 1. Overwrite
      wf.upsertSearchAttributes([{ key: keyword, value: 'new' }]);
      checkWorkflowValues('new', 1);
    }
  });
  wf.setHandler(finish, () => {
    finished = true;
  });
  // Keep the run open so the close record cannot mask an unindexed unset.
  await wf.condition(() => finished);
}
