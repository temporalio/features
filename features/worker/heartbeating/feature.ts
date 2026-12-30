import * as assert from 'node:assert/strict';
import { setTimeout } from 'node:timers/promises';
import { Feature } from '@temporalio/harness';
import { workflow } from './feature.workflow';

export const feature = new Feature({
  workflow,
  workflowsPath: require.resolve('./feature.workflow'),
  runtimeOptions: { workerHeartbeatInterval: '1s' },
  execute: async (runner) => {
    const { namespace, taskQueue } = runner.options;
    const { client } = runner;
    const deadline = Date.now() + 30_000;
    let instanceKey: string | undefined;
    let firstHeartbeat: bigint | undefined;

    while (Date.now() < deadline) {
      // 1. List workers
      if (!instanceKey) {
        const response = await client.withDeadline(deadline, () =>
          client.workflowService.listWorkers({ namespace, query: `TaskQueue="${taskQueue}"` }),
        );
        const listed = response.workersInfo.find((info) => info.workerHeartbeat?.taskQueue === taskQueue);
        if (listed) {
          const key = listed.workerHeartbeat?.workerInstanceKey;
          assert.ok(key, 'Listed worker has no instance key');
          instanceKey = key;
        }
      }
      // 2. Describe the worker
      if (instanceKey) {
        const response = await client.withDeadline(deadline, () =>
          client.workflowService.describeWorker({ namespace, workerInstanceKey: instanceKey }),
        );
        const heartbeat = response.workerInfo?.workerHeartbeat;
        assert.ok(heartbeat, 'Described worker has no heartbeat');
        assert.equal(heartbeat.workerInstanceKey, instanceKey);
        assert.equal(heartbeat.taskQueue, taskQueue);
        assert.ok(heartbeat.heartbeatTime, 'Described worker has no heartbeat timestamp');
        const time =
          BigInt(heartbeat.heartbeatTime.seconds?.toString() ?? '0') * 1_000_000_000n +
          BigInt(heartbeat.heartbeatTime.nanos ?? 0);
        // 3. Recurring heartbeat
        if (firstHeartbeat !== undefined && time > firstHeartbeat) {
          return await runner.executeSingleParameterlessWorkflow();
        }
        firstHeartbeat ??= time;
      }
      await setTimeout(250);
    }
    throw new Error(`Timed out waiting for recurring heartbeat on ${taskQueue} (instance ${instanceKey})`);
  },
});
