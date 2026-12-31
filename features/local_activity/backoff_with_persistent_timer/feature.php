<?php

declare(strict_types=1);

namespace Harness\Feature\LocalActivity\BackoffWithPersistentTimer;

use Harness\Attribute\Check;
use Harness\Runtime\Feature;
use Temporal\Activity;
use Temporal\Activity\ActivityInterface;
use Temporal\Activity\ActivityMethod;
use Temporal\Activity\LocalActivityOptions;
use Temporal\Client\WorkflowClientInterface;
use Temporal\Client\WorkflowOptions;
use Temporal\Common\RetryOptions;
use Temporal\DataConverter\Type;
use Temporal\Exception\Failure\ApplicationFailure;
use Temporal\Workflow;
use Temporal\Workflow\WorkflowInterface;
use Temporal\Workflow\WorkflowMethod;
use Webmozart\Assert\Assert;

const ACTIVITY_NAME = 'persistent-backoff-fail-once';
const RETRY_BACKOFF_SECONDS = 4;

#[WorkflowInterface]
class FeatureWorkflow
{
    #[WorkflowMethod('Workflow')]
    public function run()
    {
        return yield Workflow::executeActivity(
            ACTIVITY_NAME,
            ['retry-input'],
            LocalActivityOptions::new()
                ->withScheduleToCloseTimeout('1 minute')
                ->withRetryOptions(RetryOptions::new()
                    ->withInitialInterval(RETRY_BACKOFF_SECONDS)
                    ->withMaximumAttempts(2)),
            Type::TYPE_STRING,
        );
    }
}

#[ActivityInterface]
class FeatureActivity
{
    #[ActivityMethod(ACTIVITY_NAME)]
    public function failOnce(string $input): string
    {
        $attempt = Activity::getInfo()->attempt;
        if ($attempt === 1) {
            throw new ApplicationFailure('first attempt fails', 'FirstAttempt', false);
        }
        return "$input:$attempt";
    }
}

class FeatureChecker
{
    #[Check]
    public static function check(WorkflowClientInterface $client, Feature $feature): void
    {
        // RoadRunner uses the Go SDK, which compares backoff with the workflow task timeout.
        $stub = $client->newUntypedWorkflowStub(
            'Workflow',
            WorkflowOptions::new()
                ->withTaskQueue($feature->taskQueue)
                ->withWorkflowExecutionTimeout('1 minute')
                ->withWorkflowTaskTimeout('3 seconds'),
        );
        $client->start($stub);
        Assert::same($stub->getResult(Type::TYPE_STRING), 'retry-input:2');

        $failureTaskId = null;
        $timerEventId = null;
        foreach ($client->getWorkflowHistory($stub->getExecution())->getEvents() as $event) {
            $marker = $event->getMarkerRecordedEventAttributes();
            if ($marker?->getMarkerName() === 'LocalActivity' && $marker->hasFailure()) {
                $failureTaskId = $marker->getWorkflowTaskCompletedEventId();
            }
            $timer = $event->getTimerStartedEventAttributes();
            if (
                $failureTaskId !== null
                && $timer?->getWorkflowTaskCompletedEventId() === $failureTaskId
                && (int) $timer->getStartToFireTimeout()?->getSeconds() === RETRY_BACKOFF_SECONDS
                && $timer->getStartToFireTimeout()->getNanos() === 0
            ) {
                $timerEventId = $event->getEventId();
            }
            if ($timerEventId !== null && $event->getTimerFiredEventAttributes()?->getStartedEventId() === $timerEventId) {
                return;
            }
        }
        Assert::notNull($failureTaskId, 'no local activity failure marker recorded in history');
        Assert::notNull($timerEventId, 'no retry backoff timer started in the same workflow task as the failure marker');
        throw new \RuntimeException('retry backoff timer did not fire');
    }
}
