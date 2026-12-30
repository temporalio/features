<?php

declare(strict_types=1);

namespace Harness\Feature\Update\AcrossReset;

use Harness\Attribute\Check;
use Harness\Runtime\Feature;
use Harness\Runtime\State;
use Ramsey\Uuid\Uuid;
use Temporal\Api\Enums\V1\ResetReapplyExcludeType;
use Temporal\Api\Enums\V1\UpdateAdmittedEventOrigin;
use Temporal\Api\Enums\V1\WorkflowTaskFailedCause;
use Temporal\Api\Workflowservice\V1\ResetWorkflowExecutionRequest;
use Temporal\Client\Update\LifecycleStage;
use Temporal\Client\Update\UpdateOptions;
use Temporal\Client\WorkflowClientInterface;
use Temporal\Client\WorkflowOptions;
use Temporal\Exception\Client\WorkflowUpdateException;
use Temporal\Exception\Failure\ApplicationFailure;
use Temporal\Workflow;
use Temporal\Workflow\WorkflowExecution;
use Webmozart\Assert\Assert;

#[Workflow\WorkflowInterface]
class FeatureWorkflow
{
    private int $count = 0;
    private bool $enabled = false;
    private bool $released = false;
    private bool $finished = false;

    #[Workflow\WorkflowMethod('Workflow')]
    public function run(): \Generator
    {
        yield Workflow::await(fn(): bool => $this->finished);
        return $this->count;
    }

    #[Workflow\SignalMethod]
    public function enable(): void
    {
        $this->enabled = true;
    }

    #[Workflow\QueryMethod]
    public function enabled(): bool
    {
        return $this->enabled;
    }

    #[Workflow\SignalMethod]
    public function release(): void
    {
        $this->released = true;
    }

    #[Workflow\SignalMethod]
    public function finish(): void
    {
        $this->finished = true;
    }

    #[Workflow\UpdateMethod]
    public function add(int $delta, bool $blocked): \Generator
    {
        if ($blocked) {
            yield Workflow::await(fn(): bool => $this->released);
        }
        return $this->count += $delta;
    }

    #[Workflow\UpdateValidatorMethod(forUpdate: 'add')]
    public function validateAdd(int $delta, bool $blocked): void
    {
        if ($delta === 0 || ($delta < 0 && !$this->enabled)) {
            throw new ApplicationFailure('invalid delta', 'InvalidDelta', true);
        }
    }
}

class FeatureChecker
{
    private const UPDATE = 'test-update';
    private const REJECTED = 'rejected-on-original';
    private const FOLLOW_UP = 'follow-up';

    #[Check]
    public function check(WorkflowClientInterface $client, State $state, Feature $feature): void
    {
        // 1. Reapplied and accepted (delta 2)
        // 2. Reapplied and rejected (delta -2)
        // 3. Reset before Update completion (delta 3)
        foreach ([[2, false, false], [-2, true, false], [3, false, true]] as [$delta, $reject, $blocked]) {
            $stub = $client->newUntypedWorkflowStub('Workflow', WorkflowOptions::new()
                ->withTaskQueue($feature->taskQueue)
                ->withWorkflowId(Uuid::uuid4()->toString())
                ->withWorkflowExecutionTimeout(60));
            $original = $client->start($stub)->getExecution();
            $boundary = $this->waitForEvent($client, $original, static fn($e): bool =>
                $e->hasWorkflowTaskCompletedEventAttributes());

            // 2. Enable Update A on the original run.
            if ($reject) {
                $stub->signal('enable');
                $deadline = microtime(true) + 30;
                while (!$stub->query('enabled')?->getValue(0)) {
                    Assert::lessThan(microtime(true), $deadline, 'Enable signal was not processed');
                    usleep(100_000);
                }
            }
            // 3. Start the blocked Update and leave it incomplete.
            $handle = $stub->startUpdate(
                UpdateOptions::new('add', $blocked ? LifecycleStage::StageAccepted : LifecycleStage::StageCompleted)
                    ->withUpdateId(self::UPDATE),
                $delta,
                $blocked,
            );
            if (!$blocked) {
                Assert::same($handle->getResult(30), $delta);
            }
            // 2. Verify that the original run rejects Update B.
            if ($reject) {
                try {
                    $stub->startUpdate(UpdateOptions::new('add', LifecycleStage::StageCompleted)
                        ->withUpdateId(self::REJECTED), 0, false)->getResult(30);
                    throw new \RuntimeException('Expected the original Update to be rejected');
                } catch (WorkflowUpdateException $e) {
                    $cause = $e->getPrevious();
                    Assert::isInstanceOf($cause, ApplicationFailure::class);
                    Assert::same($cause->getType(), 'InvalidDelta');
                }
            }
            $this->checkHistory($client, $original, !$blocked, false);

            $request = (new ResetWorkflowExecutionRequest())
                ->setNamespace($state->namespace)
                ->setWorkflowExecution($original->toProtoWorkflowExecution())
                ->setReason('verify Update reapplication')
                ->setRequestId(Uuid::uuid4()->toString())
                ->setWorkflowTaskFinishEventId($boundary)
                // 2. Exclude the enable signal so the reset run rejects Update A.
                ->setResetReapplyExcludeTypes($reject ? [ResetReapplyExcludeType::RESET_REAPPLY_EXCLUDE_TYPE_SIGNAL] : []);
            $runId = $client->getServiceClient()->ResetWorkflowExecution($request)->getRunId();
            Assert::notEmpty($runId);
            Assert::notSame($runId, $original->getRunID());
            $resetStub = $client->newUntypedRunningWorkflowStub($original->getID(), $runId);
            $reset = $resetStub->getExecution();
            $followUp = !$reject && !$blocked;
            $expected = $reject ? 0 : $delta;

            if (!$reject) {
                $this->waitForEvent($client, $reset, static fn($e): bool =>
                    $e->getWorkflowExecutionUpdateAcceptedEventAttributes()?->getProtocolInstanceId() === self::UPDATE);
                // 3. Verify the Update is still pending before releasing it on the reset run.
                if ($blocked) {
                    $this->checkHistory($client, $reset, false, false, $boundary, $original->getRunID());
                    $resetStub->signal('release');
                }
                Assert::same($resetStub->getUpdateHandle(self::UPDATE)->getResult(30), $delta);
            }
            // 1. Send a fresh Update after the reapplied Update completes.
            if ($followUp) {
                $expected += 5;
                $update = $resetStub->startUpdate(
                    UpdateOptions::new('add', LifecycleStage::StageCompleted)->withUpdateId(self::FOLLOW_UP),
                    5,
                    false,
                );
                Assert::same($update->getResult(30), $expected);
            }
            $resetStub->signal('finish');
            Assert::same($resetStub->getResult(null, 30), $expected);
            $this->checkHistory($client, $reset, !$reject, $reject, $boundary, $original->getRunID(), $followUp);
        }
    }

    private function waitForEvent(WorkflowClientInterface $client, WorkflowExecution $execution, callable $predicate): int
    {
        $deadline = microtime(true) + 30;
        do {
            foreach ($client->getWorkflowHistory($execution) as $event) {
                if ($predicate($event)) {
                    return (int) $event->getEventId();
                }
            }
            usleep(100_000);
        } while (microtime(true) < $deadline);
        throw new \RuntimeException('Expected history event was not recorded');
    }

    private function checkHistory(
        WorkflowClientInterface $client,
        WorkflowExecution $execution,
        bool $completed,
        bool $rejected,
        int $boundary = 0,
        ?string $originalRunId = null,
        bool $followUp = false,
    ): void {
        $reset = $admitted = $accepted = $completion = 0;
        $followUpAccepted = $followUpCompleted = 0;
        foreach ($client->getWorkflowHistory($execution) as $event) {
            $id = (int) $event->getEventId();
            if ($id === $boundary) {
                $failure = $event->getWorkflowTaskFailedEventAttributes();
                Assert::same($failure?->getCause(), WorkflowTaskFailedCause::WORKFLOW_TASK_FAILED_CAUSE_RESET_WORKFLOW);
                Assert::same($failure->getBaseRunId(), $originalRunId);
                Assert::same($failure->getNewRunId(), $execution->getRunID());
                $reset = $id;
            }
            if ($a = $event->getWorkflowExecutionUpdateAdmittedEventAttributes()) {
                Assert::same($a->getRequest()?->getMeta()?->getUpdateId(), self::UPDATE);
                Assert::same($a->getOrigin(), UpdateAdmittedEventOrigin::UPDATE_ADMITTED_EVENT_ORIGIN_REAPPLY);
                Assert::same($admitted, 0);
                $admitted = $id;
            }
            if ($a = $event->getWorkflowExecutionUpdateAcceptedEventAttributes()) {
                if ($a->getProtocolInstanceId() === self::FOLLOW_UP) {
                    Assert::true($followUp);
                    Assert::same($followUpAccepted, 0);
                    $followUpAccepted = $id;
                    continue;
                }
                Assert::same($a->getProtocolInstanceId(), self::UPDATE);
                Assert::same($accepted, 0);
                $accepted = $id;
            }
            if ($a = $event->getWorkflowExecutionUpdateCompletedEventAttributes()) {
                if ($followUpAccepted !== 0 && (int) $a->getAcceptedEventId() === $followUpAccepted) {
                    Assert::same($followUpCompleted, 0);
                    $followUpCompleted = $id;
                    continue;
                }
                Assert::same((int) $a->getAcceptedEventId(), $accepted);
                Assert::same($completion, 0);
                $completion = $id;
            }
            Assert::false($event->hasWorkflowExecutionUpdateRejectedEventAttributes());
        }
        Assert::same($reset, $boundary);
        $boundary === 0 ? Assert::same($admitted, 0) : Assert::greaterThan($admitted, $reset);
        $rejected ? Assert::same($accepted, 0) : Assert::greaterThan($accepted, $admitted);
        $completed ? Assert::greaterThan($completion, $accepted) : Assert::same($completion, 0);
        if ($followUp) {
            Assert::greaterThan($followUpAccepted, $completion);
            Assert::greaterThan($followUpCompleted, $followUpAccepted);
        }
    }
}
