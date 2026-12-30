<?php

declare(strict_types=1);

namespace Harness\Feature\Schedule\OverlapSkip;

use Carbon\CarbonInterval;
use Harness\Attribute\Check;
use Harness\Runtime\Feature;
use Harness\Runtime\State;
use Ramsey\Uuid\Uuid;
use Temporal\Client\Schedule\Action\StartWorkflowAction;
use Temporal\Client\Schedule\Info\ScheduleInfo;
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
        // 1. Create a paused SKIP schedule with a blocking workflow.
        $handle = $client->createSchedule(
            schedule: Schedule::new()
                ->withAction(StartWorkflowAction::new('Workflow')
                    ->withWorkflowId(Uuid::uuid4()->toString())
                    ->withTaskQueue($feature->taskQueue))
                ->withSpec(ScheduleSpec::new()->withIntervalList(CarbonInterval::hour()))
                ->withPolicies(SchedulePolicies::new()->withOverlapPolicy(ScheduleOverlapPolicy::Skip))
                ->withState(ScheduleState::new()->withPaused(true)),
            options: ScheduleOptions::new()->withNamespace($runtime->namespace),
            scheduleId: Uuid::uuid4()->toString(),
        );

        $waitFor = static function (int $running, int $skipped) use ($handle): ScheduleInfo {
            $deadline = \hrtime(true) + 10_000_000_000;
            do {
                $info = $handle->describe()->info;
                if (\count($info->runningWorkflows) === $running
                    && $info->numActions === 1
                    && $info->numActionsSkippedOverlap === $skipped) {
                    return $info;
                }
                \usleep(100_000);
            } while (\hrtime(true) < $deadline);

            throw new \RuntimeException("Expected $running running and $skipped skipped actions");
        };

        try {
            // 2. Trigger once and verify one action is running.
            $handle->trigger();
            $waitFor(1, 0);

            // 3. Trigger again while the first action is running and verify the trigger is skipped due to overlap.
            $handle->trigger();
            $execution = $waitFor(1, 1)->runningWorkflows[0];

            // 4. Unblock the workflow and verify one action was taken and one was skipped due to overlap.
            $workflowHandle = $wfClient->newUntypedRunningWorkflowStub(
                $execution->getID(),
                $execution->getRunID(),
                workflowType: 'Workflow',
            );
            $workflowHandle->signal('unblock');
            $workflowHandle->getResult(timeout: 10);

            $waitFor(0, 1);
        } finally {
            $handle->delete();
        }
    }
}
