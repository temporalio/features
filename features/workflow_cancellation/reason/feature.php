<?php

declare(strict_types=1);

namespace Harness\Feature\WorkflowCancellation\Reason;

use Harness\Attribute\Check;
use Harness\Attribute\Stub;
use Temporal\Api\Enums\V1\EventType;
use Temporal\Client\WorkflowClientInterface;
use Temporal\Client\WorkflowStubInterface;
use Temporal\Exception\Failure\CanceledFailure;
use Temporal\Workflow;
use Temporal\Workflow\WorkflowInterface;
use Temporal\Workflow\WorkflowMethod;
use Webmozart\Assert\Assert;

const CANCEL_REASON = 'cancelled by the client';

#[WorkflowInterface]
class FeatureWorkflow
{
    #[WorkflowMethod('Workflow')]
    public function run(): string
    {
        try {
            Workflow::await(static fn(): bool => false);
        } catch (CanceledFailure $e) {
            return $e->getOriginalMessage();
        }
    }
}

class FeatureChecker
{
    #[Check]
    public static function check(
        #[Stub('Workflow')] WorkflowStubInterface $stub,
        WorkflowClientInterface $client,
    ): void {
        self::waitForFirstWorkflowTask($client, $stub);
        $stub->cancel(CANCEL_REASON);
        Assert::same($stub->getResult(), self::sdkSendsCancelReason() ? CANCEL_REASON : '');
    }

    private static function sdkSendsCancelReason(): bool
    {
        return (new \ReflectionMethod(WorkflowStubInterface::class, 'cancel'))->getNumberOfParameters() > 0;
    }

    private static function waitForFirstWorkflowTask(
        WorkflowClientInterface $client,
        WorkflowStubInterface $stub,
    ): void {
        $deadline = \microtime(true) + 60;
        do {
            foreach ($client->getWorkflowHistory($stub->getExecution()) as $event) {
                if ($event->getEventType() === EventType::EVENT_TYPE_WORKFLOW_TASK_COMPLETED) {
                    return;
                }
            }
            \usleep(100_000);
        } while (\microtime(true) < $deadline);

        throw new \RuntimeException('The workflow did not complete its first workflow task.');
    }
}
