<?php

declare(strict_types=1);

namespace Harness\Feature\Signal\Activities;

use Harness\Attribute\Check;
use Harness\Attribute\Stub;
use Temporal\Activity\ActivityInterface;
use Temporal\Activity\ActivityMethod;
use Temporal\Activity\ActivityOptions;
use Temporal\Client\WorkflowStubInterface;
use Temporal\Workflow;
use Temporal\Workflow\SignalMethod;
use Temporal\Workflow\WorkflowInterface;
use Temporal\Workflow\WorkflowMethod;
use Webmozart\Assert\Assert;

const ACTIVITY_COUNT = 5;
const ACTIVITY_RESULT = 6;

#[WorkflowInterface]
class FeatureWorkflow
{
    private int $total = 0;

    #[WorkflowMethod('Workflow')]
    public function run(): int
    {
        Workflow::await(fn(): bool => $this->total > 0);
        return $this->total;
    }

    #[SignalMethod('mySignal')]
    public function mySignal(): void
    {
        $promises = [];
        for ($i = 0; $i < ACTIVITY_COUNT; ++$i) {
            $promises[] = Workflow::async(static fn() => Workflow::executeActivity(
                'result',
                options: ActivityOptions::new()->withStartToCloseTimeout(10)
            ));
        }

        $this->total = \array_sum(Workflow::all($promises));
    }
}

#[ActivityInterface]
class FeatureActivity
{
    #[ActivityMethod('result')]
    public function result(): int
    {
        return ACTIVITY_RESULT;
    }
}

class FeatureChecker
{
    #[Check]
    public static function check(
        #[Stub('Workflow')] WorkflowStubInterface $stub,
    ): void {
        $stub->signal('mySignal');
        Assert::same($stub->getResult(), ACTIVITY_COUNT * ACTIVITY_RESULT);
    }
}
