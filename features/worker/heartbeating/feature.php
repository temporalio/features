<?php

declare(strict_types=1);

namespace Harness\Feature\Worker\Heartbeating;

use Harness\Attribute\Check;
use Harness\Runtime\Feature;
use Harness\Runtime\State;
use Temporal\Api\Enums\V1\WorkerStatus;
use Temporal\Api\Workflowservice\V1\DescribeWorkerRequest;
use Temporal\Api\Workflowservice\V1\ListWorkersRequest;
use Temporal\Client\GRPC\Context;
use Temporal\Client\GRPC\ServiceClientInterface;
use Temporal\Workflow\WorkflowInterface;
use Temporal\Workflow\WorkflowMethod;
use Webmozart\Assert\Assert;

#[WorkflowInterface]
class FeatureWorkflow
{
    #[WorkflowMethod('Workflow')]
    public function run(): void {}
}

class FeatureChecker
{
    #[Check]
    public static function check(ServiceClientInterface $serviceClient, Feature $feature, State $runtime): void
    {
        $taskQueue = $feature->taskQueue;
        $list = (new ListWorkersRequest())
            ->setNamespace($runtime->namespace)
            ->setQuery("TaskQueue=\"{$taskQueue}\"");
        $deadline = new \DateTimeImmutable('+30 seconds');
        $context = Context::default()->withDeadline($deadline);
        $instanceKey = null;
        $firstHeartbeat = null;

        while (new \DateTimeImmutable() < $deadline) {
            // 1. List workers
            if ($instanceKey === null) {
                $response = $serviceClient->ListWorkers($list, $context);
                foreach ($response->getWorkersInfo() as $worker) {
                    $heartbeat = $worker->getWorkerHeartbeat();
                    if ($heartbeat?->getTaskQueue() === $taskQueue
                        && $heartbeat->getStatus() === WorkerStatus::WORKER_STATUS_RUNNING) {
                        $instanceKey = $heartbeat->getWorkerInstanceKey();
                        Assert::stringNotEmpty($instanceKey, 'Listed worker has no instance key');
                        break;
                    }
                }
            }
            // 2. Describe the worker
            if ($instanceKey !== null) {
                $request = (new DescribeWorkerRequest())
                    ->setNamespace($runtime->namespace)
                    ->setWorkerInstanceKey($instanceKey);
                $heartbeat = $serviceClient->DescribeWorker($request, $context)->getWorkerInfo()?->getWorkerHeartbeat();
                Assert::notNull($heartbeat, 'Described worker has no heartbeat');
                Assert::same($heartbeat->getWorkerInstanceKey(), $instanceKey);
                Assert::same($heartbeat->getTaskQueue(), $taskQueue);
                $timestamp = $heartbeat->getHeartbeatTime();
                Assert::notNull($timestamp, 'Described worker has no heartbeat timestamp');

                $time = [(int) $timestamp->getSeconds(), $timestamp->getNanos()];
                // 3. Recurring heartbeat
                if ($firstHeartbeat !== null && $time > $firstHeartbeat) {
                    return;
                }
                $firstHeartbeat ??= $time;
            }
            \usleep(250_000);
        }

        throw new \RuntimeException("Timed out waiting for a recurring heartbeat on task queue {$taskQueue}");
    }
}
