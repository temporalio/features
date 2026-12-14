<?php

declare(strict_types=1);

namespace Harness\Feature\SideEffect\CallbackFailureCaught;

use Harness\Attribute\Check;
use Harness\Attribute\Stub;
use Temporal\Client\WorkflowStubInterface;
use Temporal\Workflow;
use Temporal\Workflow\WorkflowInterface;
use Temporal\Workflow\WorkflowMethod;
use Webmozart\Assert\Assert;

#[WorkflowInterface]
class FeatureWorkflow
{
    private static array $calledWorkflowIds = [];

    #[WorkflowMethod('Workflow')]
    public function run()
    {
        $workflowId = Workflow::getInfo()->execution->getID();

        try {
            return yield Workflow::sideEffect(static function () use ($workflowId): string {
                if (!isset(self::$calledWorkflowIds[$workflowId])) {
                    self::$calledWorkflowIds[$workflowId] = true;
                    throw new \RuntimeException('first call failed');
                }

                return 'second call';
            });
        } catch (\Throwable) {
            return 'caught';
        }
    }
}

class FeatureChecker
{
    #[Check]
    public static function check(#[Stub('Workflow')] WorkflowStubInterface $stub): void
    {
        Assert::same($stub->getResult(), 'second call');
    }
}
