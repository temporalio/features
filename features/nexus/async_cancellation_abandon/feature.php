<?php

declare(strict_types=1);

namespace Harness\Feature\Nexus\AsyncCancellationAbandon;

use Harness\Attribute\Check;
use Harness\Runtime\Feature;
use Temporal\Client\WorkflowClientInterface;
use Temporal\Client\WorkflowOptions;
use Temporal\Exception\Failure\CanceledFailure;
use Temporal\Nexus\Attribute\Operation;
use Temporal\Nexus\Attribute\Service;
use Temporal\Nexus\Attribute\ServiceHandler;
use Temporal\Nexus\Handler\OperationStartResult;
use Temporal\Nexus\NexusClient;
use Temporal\Workflow;
use Temporal\Workflow\NexusOperationCancellationType;
use Temporal\Workflow\NexusOperationOptions;
use Temporal\Workflow\SignalMethod;
use Temporal\Workflow\WorkflowInterface;
use Temporal\Workflow\WorkflowMethod;
use Webmozart\Assert\Assert;

#[Service(name: 'test-service')]
interface TestService
{
    #[Operation(name: 'block')]
    public function block(string $id): string;
}

#[ServiceHandler(TestService::class)]
class TestServiceHandler
{
    public function block(NexusClient $client, string $id): OperationStartResult
    {
        return $client->startWorkflow(
            BlockingWorkflow::class,
            WorkflowOptions::new()->withWorkflowId($id),
            $id,
        );
    }
}

#[WorkflowInterface]
class BlockingWorkflow
{
    private bool $released = false;

    #[SignalMethod('release')]
    public function release(): void
    {
        $this->released = true;
    }

    #[WorkflowMethod('AsyncCancellationAbandonBlockingWorkflow')]
    public function run(string $id)
    {
        yield Workflow::await(fn(): bool => $this->released);

        return 'released';
    }
}

#[WorkflowInterface]
class FeatureWorkflow
{
    #[WorkflowMethod('Workflow')]
    public function run(string $endpoint)
    {
        $stub = Workflow::newUntypedNexusServiceStub(
            NexusOperationOptions::new()
                ->withEndpoint($endpoint)
                ->withService('test-service')
                ->withCancellationType(NexusOperationCancellationType::Abandon)
                ->withScheduleToCloseTimeout('1 minute'),
        );
        $id = Workflow::getInfo()->execution->getID() . '-handler';

        $handle = null;
        $scope = Workflow::async(static function () use ($stub, $id, &$handle) {
            $handle = yield $stub->start('block', [$id], 'string');
            yield $handle->getResult();
        });

        yield Workflow::await(static function () use (&$handle): bool {
            return $handle !== null;
        });
        Assert::stringNotEmpty($handle->getOperationToken());
        $scope->cancel();

        try {
            yield $scope;
        } catch (CanceledFailure) {
            return 'canceled';
        }

        throw new \RuntimeException('Expected local cancellation');
    }
}

class FeatureChecker
{
    #[Check]
    public static function check(WorkflowClientInterface $client, Feature $feature): void
    {
        Assert::notNull($feature->nexusEndpoint, 'Nexus endpoint is not provided by the runner');

        $stub = $client->newUntypedWorkflowStub(
            'Workflow',
            WorkflowOptions::new()
                ->withTaskQueue($feature->taskQueue)
                ->withWorkflowExecutionTimeout('1 minute'),
        );
        $client->start($stub, $feature->nexusEndpoint);

        Assert::same($stub->getResult('string'), 'canceled');

        $handler = $client->newUntypedRunningWorkflowStub($stub->getExecution()->getID() . '-handler');
        $handler->signal('release');
        Assert::same($handler->getResult('string'), 'released');

        $events = [];
        foreach ($client->getWorkflowHistory($stub->getExecution())->getEvents() as $event) {
            if (\str_starts_with((string) $event->getAttributes(), 'nexus_operation_')) {
                $events[] = $event->getAttributes();
            }
        }
        Assert::same($events, [
            'nexus_operation_scheduled_event_attributes',
            'nexus_operation_started_event_attributes',
        ]);
    }
}
