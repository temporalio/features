<?php

declare(strict_types=1);

namespace Harness\Feature\ChildWorkflow\Signal;

use Harness\Attribute\Check;
use Harness\Attribute\Stub;
use Temporal\Client\WorkflowStubInterface;
use Temporal\Workflow;
use Temporal\Workflow\SignalMethod;
use Temporal\Workflow\WorkflowInterface;
use Temporal\Workflow\WorkflowMethod;
use Webmozart\Assert\Assert;

/**
 * A Workflow that starts a Child Workflow, unblocks it, and returns the result of the child workflow.
 */
#[WorkflowInterface]
class MainWorkflow
{
    #[WorkflowMethod('MainWorkflow')]
    public function run(): string
    {
        $workflow = Workflow::newChildWorkflowStub(
            ChildWorkflow::class,
            // TODO: remove after https://github.com/temporalio/sdk-php/issues/451 is fixed
            Workflow\ChildWorkflowOptions::new()->withTaskQueue(Workflow::getInfo()->taskQueue),
        );
        $handle = Workflow::async(fn() => $workflow->run());
        $workflow->signal('unblock');
        return $handle->await();
    }
}

/**
 * A workflow that waits for a signal and returns the data received.
 */
#[WorkflowInterface]
class ChildWorkflow
{
    private ?string $message = null;

    #[WorkflowMethod('ChildWorkflow')]
    public function run(): string
    {
        Workflow::await(fn(): bool => $this->message !== null);
        return $this->message;
    }

    #[SignalMethod('signal')]
    public function signal(string $message): void
    {
        $this->message = $message;
    }
}

class FeatureChecker
{
    #[Check]
    public static function check(#[Stub('MainWorkflow')] WorkflowStubInterface $stub): void
    {
        Assert::same($stub->getResult(), 'unblock');
    }
}
