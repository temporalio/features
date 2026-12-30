<?php

declare(strict_types=1);

namespace Harness\Feature\Activity\StandaloneCancel;

use Harness\Attribute\Check;
use Harness\Runtime\Feature;
use Harness\Runtime\State;
use Ramsey\Uuid\Uuid;
use Temporal\Activity;
use Temporal\Activity\ActivityInterface;
use Temporal\Activity\ActivityMethod;
use Temporal\Client\Activity\ActivityExecutionStatus;
use Temporal\Client\Activity\StartActivityOptions;
use Temporal\Client\ActivityClient;
use Temporal\Client\ClientOptions;
use Temporal\Client\GRPC\ServiceClientInterface;
use Temporal\Common\RetryOptions;
use Temporal\Exception\Client\ActivityFailedException;
use Temporal\Exception\Failure\CanceledFailure;
use Webmozart\Assert\Assert;

#[ActivityInterface]
class FeatureActivity
{
    #[ActivityMethod('heartbeatUntilCanceled')]
    public function heartbeatUntilCanceled(): void
    {
        while (true) {
            Activity::heartbeat('running');
            \usleep(100_000);
        }
    }
}

class FeatureChecker
{
    #[Check]
    public static function check(
        ServiceClientInterface $serviceClient,
        Feature $feature,
        State $runtime,
    ): void {
        $client = ActivityClient::create(
            serviceClient: $serviceClient,
            options: (new ClientOptions())->withNamespace($runtime->namespace),
        );

        // 1. Start the heartbeating standalone activity.
        $handle = $client->start(
            'heartbeatUntilCanceled',
            StartActivityOptions::new()
                ->withId(Uuid::uuid4()->toString())
                ->withTaskQueue($feature->taskQueue)
                ->withStartToCloseTimeout('1 minute')
                ->withHeartbeatTimeout('5 seconds')
                ->withRetryOptions(RetryOptions::new()->withMaximumAttempts(1)),
        );

        // 2. Wait for a recorded heartbeat from the running activity.
        $deadline = \hrtime(true) + 30_000_000_000;
        while (true) {
            Assert::true(\hrtime(true) < $deadline, 'Activity did not record a heartbeat before the deadline');
            $desc = $handle->describe();
            if ($desc->info->status === ActivityExecutionStatus::Running && $desc->totalHeartbeatCount > 0) {
                break;
            }
            \usleep(100_000);
        }

        // 3. Cancel the activity through its handle.
        $handle->cancel();

        // 4. Assert the handle result fails with cancellation.
        try {
            $handle->getResult();
            throw new \LogicException('Expected an activity cancellation error');
        } catch (ActivityFailedException $error) {
            Assert::isInstanceOf($error->getPrevious(), CanceledFailure::class);
        }

        // 5. Assert the terminal status is Canceled.
        Assert::same($handle->describe()->info->status, ActivityExecutionStatus::Canceled);
    }
}
