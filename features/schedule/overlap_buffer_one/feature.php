<?php

declare(strict_types=1);

namespace Harness\Feature\Schedule\OverlapBufferOne;

use Carbon\CarbonInterval;
use Harness\Attribute\Check;
use Harness\Runtime\Feature;
use Harness\Runtime\State;
use Ramsey\Uuid\Uuid;
use Temporal\Api\Common\V1\WorkflowExecution;
use Temporal\Api\Schedule\V1\ScheduleInfo;
use Temporal\Api\Workflowservice\V1\DescribeScheduleRequest;
use Temporal\Client\Schedule\Action\StartWorkflowAction;
use Temporal\Client\Schedule\Policy\ScheduleOverlapPolicy;
use Temporal\Client\Schedule\Policy\SchedulePolicies;
use Temporal\Client\Schedule\Schedule;
use Temporal\Client\Schedule\ScheduleOptions;
use Temporal\Client\Schedule\Spec\ScheduleSpec;
use Temporal\Client\Schedule\Spec\ScheduleState;
use Temporal\Client\ScheduleClientInterface;
use Temporal\Client\WorkflowClientInterface;
use Temporal\Workflow;
use Temporal\Workflow\SignalMethod;
use Temporal\Workflow\WorkflowInterface;
use Temporal\Workflow\WorkflowMethod;
use Webmozart\Assert\Assert;

#[WorkflowInterface]
class FeatureWorkflow
{
    private bool $unblocked = false;

    #[WorkflowMethod('Workflow')]
    public function run(): \Generator
    {
        yield Workflow::await(fn(): bool => $this->unblocked);
    }

    #[SignalMethod('unblock')]
    public function unblock(): void
    {
        $this->unblocked = true;
    }
}

class FeatureChecker
{
    #[Check]
    public static function check(
        ScheduleClientInterface $client,
        WorkflowClientInterface $wfClient,
        Feature $feature,
        State $runtime,
    ): void {
        // 1. Create a paused BUFFER_ONE schedule with a blocking workflow.
        $handle = $client->createSchedule(
            schedule: Schedule::new()
                ->withAction(StartWorkflowAction::new('Workflow')
                    ->withWorkflowId(Uuid::uuid4()->toString())
                    ->withTaskQueue($feature->taskQueue))
                ->withSpec(ScheduleSpec::new()->withIntervalList(CarbonInterval::hour()))
                ->withPolicies(SchedulePolicies::new()->withOverlapPolicy(ScheduleOverlapPolicy::BufferOne))
                ->withState(ScheduleState::new()->withPaused(true)),
            options: ScheduleOptions::new()->withNamespace($runtime->namespace),
            scheduleId: Uuid::uuid4()->toString(),
        );

        $request = (new DescribeScheduleRequest())
            ->setNamespace($runtime->namespace)
            ->setScheduleId($handle->getID());
        $service = $wfClient->getServiceClient();

        $waitFor = static function (int $running, int $actions, int $buffered, int $skipped) use ($service, $request): ScheduleInfo {
            $deadline = \hrtime(true) + 10_000_000_000;
            do {
                $info = $service->DescribeSchedule($request)->getInfo();
                if ($info !== null
                    && \count($info->getRunningWorkflows()) === $running
                    && (int) $info->getActionCount() === $actions
                    && (int) $info->getBufferSize() === $buffered
                    && (int) $info->getOverlapSkipped() === $skipped) {
                    return $info;
                }
                \usleep(100_000);
            } while (\hrtime(true) < $deadline);

            throw new \RuntimeException("Expected $running running, $actions taken, $buffered buffered, and $skipped skipped actions");
        };

        $unblock = static function (WorkflowExecution $execution) use ($wfClient): void {
            $workflowHandle = $wfClient->newUntypedRunningWorkflowStub(
                $execution->getWorkflowId(),
                $execution->getRunId(),
                workflowType: 'Workflow',
            );
            $workflowHandle->signal('unblock');
            $workflowHandle->getResult(timeout: 10);
        };

        try {
            // 2. Trigger once and verify one action is running.
            $handle->trigger();
            $waitFor(1, 1, 0, 0);

            // 3. Trigger twice more while the first action is running.
            //    Verify one is buffered and one is skipped due to overlap.
            $handle->trigger();
            $waitFor(1, 1, 1, 0);

            $handle->trigger();
            $first = $waitFor(1, 1, 1, 1)->getRunningWorkflows()[0];

            // 4. Unblock the first workflow, verify the buffered action starts a new run, then unblock it.
            //    Verify two actions were taken, none are buffered, and one was skipped due to overlap.
            $unblock($first);

            $second = $waitFor(1, 2, 0, 1)->getRunningWorkflows()[0];
            Assert::notSame($first->getRunId(), $second->getRunId());

            $unblock($second);

            $waitFor(0, 2, 0, 1);
        } finally {
            $handle->delete();
        }
    }
}
