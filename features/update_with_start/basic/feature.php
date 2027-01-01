<?php

declare(strict_types=1);

namespace Harness\Feature\UpdateWithStart\Basic;

use Harness\Attribute\Check;
use Harness\Runtime\Feature;
use Ramsey\Uuid\Uuid;
use Temporal\Client\Update\LifecycleStage;
use Temporal\Client\Update\UpdateOptions;
use Temporal\Client\WorkflowClientInterface;
use Temporal\Client\WorkflowOptions;
use Temporal\Common\WorkflowIdConflictPolicy;
use Temporal\Exception\Client\WorkflowExecutionAlreadyStartedException;
use Temporal\Exception\Client\WorkflowUpdateException;
use Temporal\Exception\Failure\ApplicationFailure;
use Temporal\Workflow;
use Temporal\Workflow\WorkflowInit;
use Temporal\Workflow\WorkflowInterface;
use Temporal\Workflow\WorkflowMethod;
use Webmozart\Assert\Assert;

#[WorkflowInterface]
class FeatureWorkflow
{
    private string $state;
    private int $counter = 0;
    private bool $finished = false;

    #[WorkflowInit]
    public function __construct(string $initial)
    {
        $this->state = $initial;
    }

    #[WorkflowMethod('Workflow')]
    public function run(string $initial)
    {
        yield Workflow::await(fn(): bool => $this->finished);
        yield Workflow::await(fn(): bool => Workflow::allHandlersFinished());
        return "{$this->state}:{$this->counter}";
    }

    #[Workflow\UpdateMethod('add')]
    public function add(int $delta): string
    {
        $this->counter += $delta;
        return "{$this->state}:{$this->counter}";
    }

    #[Workflow\UpdateValidatorMethod(forUpdate: 'add')]
    public function validateAdd(int $delta): void
    {
        if ($delta < 0) {
            throw new ApplicationFailure(
                "delta must be non-negative: {$delta}",
                'InvalidDelta',
                false,
            );
        }
    }

    #[Workflow\SignalMethod('finish')]
    public function finish(): void
    {
        $this->finished = true;
    }
}

class FeatureChecker
{
    #[Check]
    public function check(
        WorkflowClientInterface $client,
        Feature $feature,
    ): void {
        $wfId = 'update-with-start-' . Uuid::uuid4()->toString();

        // 1. New run
        $stub1 = $client->newUntypedWorkflowStub(
            'Workflow',
            WorkflowOptions::new()
                ->withWorkflowId($wfId)
                ->withTaskQueue($feature->taskQueue)
                ->withWorkflowExecutionTimeout('1 minute')
                ->withWorkflowIdConflictPolicy(WorkflowIdConflictPolicy::UseExisting),
        );
        $handle1 = $client->updateWithStart(
            $stub1,
            UpdateOptions::new('add', LifecycleStage::StageCompleted),
            [1],
            ['start-1'],
        );
        Assert::same($handle1->getResult(), 'start-1:1');
        $exec1 = $handle1->getExecution();
        Assert::same($exec1->getID(), $wfId);
        Assert::notEmpty($exec1->getRunID());

        // 2. USE_EXISTING attaches to existing run without applying replacement start input
        $stub2 = $client->newUntypedWorkflowStub(
            'Workflow',
            WorkflowOptions::new()
                ->withWorkflowId($wfId)
                ->withTaskQueue($feature->taskQueue)
                ->withWorkflowExecutionTimeout('1 minute')
                ->withWorkflowIdConflictPolicy(WorkflowIdConflictPolicy::UseExisting),
        );
        $handle2 = $client->updateWithStart(
            $stub2,
            UpdateOptions::new('add', LifecycleStage::StageCompleted),
            [2],
            ['start-replacement'],
        );
        Assert::same($handle2->getResult(), 'start-1:3');
        Assert::same($handle2->getExecution()->getRunID(), $exec1->getRunID());

        // 3. FAIL fails on already-running workflow and leaves it untouched
        $stubFail = $client->newUntypedWorkflowStub(
            'Workflow',
            WorkflowOptions::new()
                ->withWorkflowId($wfId)
                ->withTaskQueue($feature->taskQueue)
                ->withWorkflowExecutionTimeout('1 minute')
                ->withWorkflowIdConflictPolicy(WorkflowIdConflictPolicy::Fail),
        );
        $failedAsExpected = false;
        try {
            $client->updateWithStart(
                $stubFail,
                UpdateOptions::new('add', LifecycleStage::StageCompleted),
                [10],
                ['start-fail'],
            );
        } catch (WorkflowExecutionAlreadyStartedException) {
            $failedAsExpected = true;
        }
        Assert::true($failedAsExpected, 'Expected WorkflowExecutionAlreadyStartedException');

        // 4. Duplicate Update ID applies the state change only once
        $dedupeUpdateId = 'update-with-start-dedupe';
        for ($i = 0; $i < 2; ++$i) {
            $stubDedupe = $client->newUntypedWorkflowStub(
                'Workflow',
                WorkflowOptions::new()
                    ->withWorkflowId($wfId)
                    ->withTaskQueue($feature->taskQueue)
                    ->withWorkflowExecutionTimeout('1 minute')
                    ->withWorkflowIdConflictPolicy(WorkflowIdConflictPolicy::UseExisting),
            );
            $handleDedupe = $client->updateWithStart(
                $stubDedupe,
                UpdateOptions::new('add', LifecycleStage::StageCompleted)
                    ->withUpdateId($dedupeUpdateId),
                [5],
                ['start-dedupe'],
            );
            Assert::same($handleDedupe->getResult(), 'start-1:8');
        }

        // 5. Validator rejection returns an error and records no WorkflowExecutionUpdateAccepted event
        $rejectWfId = 'update-with-start-reject-' . Uuid::uuid4()->toString();
        $stubReject = $client->newUntypedWorkflowStub(
            'Workflow',
            WorkflowOptions::new()
                ->withWorkflowId($rejectWfId)
                ->withTaskQueue($feature->taskQueue)
                ->withWorkflowExecutionTimeout('1 minute')
                ->withWorkflowIdConflictPolicy(WorkflowIdConflictPolicy::Fail),
        );
        $rejectedAsExpected = false;
        try {
            $client->updateWithStart(
                $stubReject,
                UpdateOptions::new('add', LifecycleStage::StageCompleted),
                [-1],
                ['start-reject'],
            );
        } catch (WorkflowUpdateException $e) {
            $previous = $e->getPrevious();
            Assert::isInstanceOf($previous, ApplicationFailure::class);
            Assert::same($previous->getType(), 'InvalidDelta');
            $rejectedAsExpected = true;
        }
        Assert::true($rejectedAsExpected, 'Expected WorkflowUpdateException');

        $rejectRunning = $client->newUntypedRunningWorkflowStub($rejectWfId);
        $rejectRunning->signal('finish');
        Assert::same($rejectRunning->getResult('string'), 'start-reject:0');

        $rejectExec = $rejectRunning->describe()->info->execution;
        foreach ($client->getWorkflowHistory($rejectExec) as $event) {
            Assert::false($event->hasWorkflowExecutionUpdateAcceptedEventAttributes());
            Assert::false($event->hasWorkflowExecutionUpdateRejectedEventAttributes());
        }

        // Finish wf-1 and verify final state + history
        $running1 = $client->newUntypedRunningWorkflowStub($exec1->getID(), $exec1->getRunID());
        $running1->signal('finish');
        Assert::same($running1->getResult('string'), 'start-1:8');

        $completedUpdates = 0;
        foreach ($client->getWorkflowHistory($exec1) as $event) {
            Assert::false($event->hasWorkflowExecutionUpdateRejectedEventAttributes());
            if ($event->hasWorkflowExecutionUpdateCompletedEventAttributes()) {
                ++$completedUpdates;
            }
        }
        Assert::same($completedUpdates, 3);
    }
}
