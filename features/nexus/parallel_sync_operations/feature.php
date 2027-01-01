<?php

declare(strict_types=1);

namespace Harness\Feature\Nexus\ParallelSyncOperations;

use Harness\Attribute\Check;
use Harness\Runtime\Feature;
use Temporal\Api\History\V1\HistoryEvent;
use Temporal\Client\WorkflowClientInterface;
use Temporal\Client\WorkflowOptions;
use Temporal\Nexus\Attribute\Operation;
use Temporal\Nexus\Attribute\Service;
use Temporal\Nexus\Attribute\ServiceHandler;
use Temporal\Promise;
use Temporal\Workflow;
use Temporal\Workflow\NexusOperationOptions;
use Temporal\Workflow\WorkflowInterface;
use Temporal\Workflow\WorkflowMethod;
use Webmozart\Assert\Assert;

const NAMES = ['one', 'two', 'three'];

#[Service(name: 'test-service')]
interface TestService
{
    #[Operation(name: 'say-hello')]
    public function sayHello(string $name): string;
}

#[ServiceHandler(TestService::class)]
final class TestServiceImpl implements TestService
{
    public function sayHello(string $name): string
    {
        return "Hello, {$name}!";
    }
}

#[WorkflowInterface]
class FeatureWorkflow
{
    #[WorkflowMethod('Workflow')]
    public function run(string $endpoint)
    {
        $service = Workflow::newNexusServiceStub(
            TestService::class,
            NexusOperationOptions::new()
                ->withEndpoint($endpoint)
                ->withScheduleToCloseTimeout('1 minute'),
        );

        $promises = [];
        foreach (NAMES as $name) {
            $promises[] = $service->sayHello($name);
        }

        return \implode(' ', yield Promise::all($promises));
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

        Assert::same($stub->getResult('string'), 'Hello, one! Hello, two! Hello, three!');

        $events = \iterator_to_array($client->getWorkflowHistory($stub->getExecution())->getEvents(), false);

        Assert::same(
            self::countEvents($events, static fn(HistoryEvent $e): bool => $e->hasNexusOperationScheduledEventAttributes()),
            \count(NAMES),
            'Expected one NexusOperationScheduled event per operation',
        );
        Assert::same(
            self::countEvents($events, static fn(HistoryEvent $e): bool => $e->hasNexusOperationCompletedEventAttributes()),
            \count(NAMES),
            'Expected one NexusOperationCompleted event per operation',
        );
        Assert::same(
            self::countEvents($events, static fn(HistoryEvent $e): bool => $e->hasNexusOperationStartedEventAttributes()),
            0,
            'Synchronous operations must not produce NexusOperationStarted events',
        );
    }

    /**
     * @param list<HistoryEvent> $events
     * @param callable(HistoryEvent): bool $predicate
     */
    private static function countEvents(array $events, callable $predicate): int
    {
        $count = 0;
        foreach ($events as $event) {
            if ($predicate($event)) {
                ++$count;
            }
        }

        return $count;
    }
}
