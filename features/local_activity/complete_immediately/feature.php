<?php

declare(strict_types=1);

namespace Harness\Feature\LocalActivity\CompleteImmediately;

use Harness\Attribute\Check;
use Harness\Attribute\Stub;
use Temporal\Activity\ActivityInterface;
use Temporal\Activity\ActivityMethod;
use Temporal\Activity\LocalActivityOptions;
use Temporal\Client\WorkflowClientInterface;
use Temporal\Client\WorkflowStubInterface;
use Temporal\DataConverter\Type;
use Temporal\Workflow;
use Temporal\Workflow\WorkflowInterface;
use Temporal\Workflow\WorkflowMethod;
use Webmozart\Assert\Assert;

const ACTIVITY_NAME = 'complete-immediately-echo';

#[WorkflowInterface]
class FeatureWorkflow
{
    #[WorkflowMethod('Workflow')]
    public function run()
    {
        return yield Workflow::executeActivity(
            ACTIVITY_NAME,
            [],
            LocalActivityOptions::new()->withStartToCloseTimeout('1 minute'),
            Type::TYPE_STRING,
        );
    }
}

#[ActivityInterface]
class FeatureActivity
{
    #[ActivityMethod(ACTIVITY_NAME)]
    public function echo(): string
    {
        return 'echo';
    }
}

class FeatureChecker
{
    #[Check]
    public static function check(
        #[Stub('Workflow')] WorkflowStubInterface $stub,
        WorkflowClientInterface $client,
    ): void {
        Assert::same($stub->getResult(), 'echo');
        $firstCompletedId = null;
        foreach ($client->getWorkflowHistory($stub->getExecution())->getEvents() as $event) {
            if ($firstCompletedId === null && $event->hasWorkflowTaskCompletedEventAttributes()) {
                $firstCompletedId = $event->getEventId();
            }
            $marker = $event->getMarkerRecordedEventAttributes();
            if ($marker?->getMarkerName() === 'LocalActivity') {
                Assert::notNull($firstCompletedId, 'no completed workflow task before the local activity marker');
                Assert::same(
                    $marker->getWorkflowTaskCompletedEventId(),
                    $firstCompletedId,
                    'local activity marker was not recorded by the first completed workflow task',
                );
                return;
            }
        }
        throw new \RuntimeException('no local activity marker recorded in history');
    }
}
