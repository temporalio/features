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
use Temporal\Api\History\V1\HistoryEvent;
use Temporal\Api\Workflowservice\V1\ResetWorkflowExecutionRequest;
use Temporal\Client\Update\LifecycleStage;
use Temporal\Client\Update\UpdateOptions;
use Temporal\Client\WorkflowClientInterface;
use Temporal\Client\WorkflowOptions;
use Temporal\Client\WorkflowStubInterface;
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
        $this->reappliedAndAccepted($client, $state, $feature);
        $this->reappliedAndRejected($client, $state, $feature);
        $this->resetBeforeCompletion($client, $state, $feature);
    }

    private function reappliedAndAccepted(WorkflowClientInterface $client, State $state, Feature $feature): void
    {
        [$original, $boundary] = $this->startRun($client, $feature);
        Assert::same($this->updateResult($original, self::UPDATE, 2), 2);

        // Reset to before the original Update, then wait for it without resending it.
        $reset = $this->resetRun($client, $state, $original, $boundary);
        $this->waitForAcceptance($client, $reset);
        Assert::same($reset->getUpdateHandle(self::UPDATE)->getResult(30), 2);
        Assert::same($this->updateResult($reset, self::FOLLOW_UP, 5), 7);
        Assert::same($this->finishRun($reset), 7);

        // History distinguishes the reapplied Update from the fresh one and proves their order.
        $updates = $this->readUpdates($client, $reset);
        Assert::count($updates, 2);
        $reapplied = $updates[self::UPDATE];
        $fresh = $updates[self::FOLLOW_UP];
        Assert::greaterThan($reapplied['admitted'], $boundary);
        Assert::greaterThan($reapplied['accepted'], $reapplied['admitted']);
        Assert::greaterThan($reapplied['completed'], $reapplied['accepted']);
        Assert::same($fresh['admitted'], 0);
        Assert::greaterThan($fresh['accepted'], $reapplied['completed']);
        Assert::greaterThan($fresh['completed'], $fresh['accepted']);
    }

    private function reappliedAndRejected(WorkflowClientInterface $client, State $state, Feature $feature): void
    {
        // On the original run, the signal allows Update A to complete but does not allow Update B.
        [$original, $boundary] = $this->startRun($client, $feature);
        $original->signal('enable');
        $deadline = microtime(true) + 30;
        while (!$original->query('enabled')?->getValue(0)) {
            Assert::lessThan(microtime(true), $deadline, 'Enable signal was not processed');
            usleep(100_000);
        }
        Assert::same($this->updateResult($original, self::UPDATE, -2), -2);
        try {
            $this->updateResult($original, self::REJECTED, 0);
            throw new \RuntimeException('Expected the original Update to be rejected');
        } catch (WorkflowUpdateException $e) {
            $cause = $e->getPrevious();
            Assert::isInstanceOf($cause, ApplicationFailure::class);
            Assert::same($cause->getType(), 'InvalidDelta');
        }
        $updates = $this->readUpdates($client, $original);
        Assert::same(array_keys($updates), [self::UPDATE]);
        $updateA = $updates[self::UPDATE];
        Assert::same($updateA['admitted'], 0);
        Assert::greaterThan($updateA['accepted'], $boundary);
        Assert::greaterThan($updateA['completed'], $updateA['accepted']);

        // Exclude the signal from reapplication so Update A is invalid on the reset run.
        $reset = $this->resetRun(
            $client,
            $state,
            $original,
            $boundary,
            ResetReapplyExcludeType::RESET_REAPPLY_EXCLUDE_TYPE_SIGNAL,
        );
        Assert::same($this->finishRun($reset), 0);

        // Check the closed run: A was readmitted but never accepted or completed, and B is absent.
        $updates = $this->readUpdates($client, $reset);
        Assert::same(array_keys($updates), [self::UPDATE]);
        $reapplied = $updates[self::UPDATE];
        Assert::greaterThan($reapplied['admitted'], $boundary);
        Assert::same($reapplied['accepted'], 0);
        Assert::same($reapplied['completed'], 0);
    }

    private function resetBeforeCompletion(WorkflowClientInterface $client, State $state, Feature $feature): void
    {
        // Leave the Update accepted but incomplete on the original run.
        [$original, $boundary] = $this->startRun($client, $feature);
        $original->startUpdate(
            UpdateOptions::new('add', LifecycleStage::StageAccepted)->withUpdateId(self::UPDATE),
            3,
            true,
        );
        $updates = $this->readUpdates($client, $original);
        Assert::same(array_keys($updates), [self::UPDATE]);
        $inFlight = $updates[self::UPDATE];
        Assert::same($inFlight['admitted'], 0);
        Assert::greaterThan($inFlight['accepted'], $boundary);
        Assert::same($inFlight['completed'], 0);

        // The same Update must still be incomplete after acceptance on the reset run.
        $reset = $this->resetRun($client, $state, $original, $boundary);
        $this->waitForAcceptance($client, $reset);
        $reapplied = $this->readUpdates($client, $reset)[self::UPDATE];
        Assert::greaterThan($reapplied['admitted'], $boundary);
        Assert::greaterThan($reapplied['accepted'], $reapplied['admitted']);
        Assert::same($reapplied['completed'], 0);

        // Release only the reset run and verify that the Update changes state once.
        $reset->signal('release');
        Assert::same($reset->getUpdateHandle(self::UPDATE)->getResult(30), 3);
        Assert::same($this->finishRun($reset), 3);
        $updates = $this->readUpdates($client, $reset);
        Assert::same(array_keys($updates), [self::UPDATE]);
        Assert::greaterThan($updates[self::UPDATE]['completed'], $reapplied['accepted']);
    }

    private function startRun(WorkflowClientInterface $client, Feature $feature): array
    {
        $stub = $client->newUntypedWorkflowStub('Workflow', WorkflowOptions::new()
            ->withTaskQueue($feature->taskQueue)
            ->withWorkflowId(Uuid::uuid4()->toString())
            ->withWorkflowExecutionTimeout(60));
        $original = $client->start($stub)->getExecution();
        $initial = $this->waitForEvent($client, $original, static fn($e): bool =>
            $e->hasWorkflowTaskCompletedEventAttributes());
        return [$stub, (int) $initial->getEventId()];
    }

    private function resetRun(
        WorkflowClientInterface $client,
        State $state,
        WorkflowStubInterface $stub,
        int $boundary,
        int ...$excludes,
    ): WorkflowStubInterface {
        $original = $stub->getExecution();
        $request = (new ResetWorkflowExecutionRequest())
            ->setNamespace($state->namespace)
            ->setWorkflowExecution($original->toProtoWorkflowExecution())
            ->setReason('verify Update reapplication')
            ->setRequestId(Uuid::uuid4()->toString())
            ->setWorkflowTaskFinishEventId($boundary)
            ->setResetReapplyExcludeTypes($excludes);
        $runId = $client->getServiceClient()->ResetWorkflowExecution($request)->getRunId();
        Assert::notEmpty($runId);
        Assert::notSame($runId, $original->getRunID());
        $reset = $client->newUntypedRunningWorkflowStub($original->getID(), $runId);
        $marker = $this->waitForEvent($client, $reset->getExecution(), static fn($e): bool =>
            (int) $e->getEventId() === $boundary);
        $failure = $marker->getWorkflowTaskFailedEventAttributes();
        Assert::same($failure?->getCause(), WorkflowTaskFailedCause::WORKFLOW_TASK_FAILED_CAUSE_RESET_WORKFLOW);
        Assert::same($failure->getBaseRunId(), $original->getRunID());
        Assert::same($failure->getNewRunId(), $runId);
        return $reset;
    }

    private function waitForAcceptance(WorkflowClientInterface $client, WorkflowStubInterface $run): void
    {
        $this->waitForEvent($client, $run->getExecution(), static fn($e): bool =>
            $e->getWorkflowExecutionUpdateAcceptedEventAttributes()?->getProtocolInstanceId() === self::UPDATE);
    }

    private function finishRun(WorkflowStubInterface $run): int
    {
        $run->signal('finish');
        return $run->getResult(null, 30);
    }

    private function updateResult(WorkflowStubInterface $run, string $id, int $delta): int
    {
        return $run->startUpdate(UpdateOptions::new('add', LifecycleStage::StageCompleted)
            ->withUpdateId($id), $delta, false)->getResult(30);
    }

    private function waitForEvent(WorkflowClientInterface $client, WorkflowExecution $execution, callable $predicate): HistoryEvent
    {
        $deadline = microtime(true) + 30;
        do {
            foreach ($client->getWorkflowHistory($execution) as $event) {
                if ($predicate($event)) {
                    return $event;
                }
            }
            usleep(100_000);
        } while (microtime(true) < $deadline);
        throw new \RuntimeException('Expected history event was not recorded');
    }

    private function readUpdates(WorkflowClientInterface $client, WorkflowStubInterface $run): array
    {
        $updates = [];
        $accepted = [];
        $empty = ['admitted' => 0, 'accepted' => 0, 'completed' => 0];
        foreach ($client->getWorkflowHistory($run->getExecution()) as $event) {
            $id = (int) $event->getEventId();
            if ($admission = $event->getWorkflowExecutionUpdateAdmittedEventAttributes()) {
                Assert::same($admission->getOrigin(), UpdateAdmittedEventOrigin::UPDATE_ADMITTED_EVENT_ORIGIN_REAPPLY);
                $key = $admission->getRequest()->getMeta()->getUpdateId();
                $updates[$key] ??= $empty;
                Assert::same($updates[$key]['admitted'], 0);
                $updates[$key]['admitted'] = $id;
            }
            if ($acceptance = $event->getWorkflowExecutionUpdateAcceptedEventAttributes()) {
                $key = $acceptance->getProtocolInstanceId();
                $updates[$key] ??= $empty;
                Assert::same($updates[$key]['accepted'], 0);
                $updates[$key]['accepted'] = $id;
                $accepted[$id] = $key;
            }
            if ($outcome = $event->getWorkflowExecutionUpdateCompletedEventAttributes()) {
                $key = $accepted[(int) $outcome->getAcceptedEventId()];
                Assert::same($updates[$key]['completed'], 0);
                $updates[$key]['completed'] = $id;
            }
            Assert::false($event->hasWorkflowExecutionUpdateRejectedEventAttributes());
        }
        return $updates;
    }
}
