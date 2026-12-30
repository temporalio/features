<?php

declare(strict_types=1);

namespace Harness\Feature\SearchAttributes\Set;

use Harness\Attribute\Check;
use Harness\Feature\SearchAttributes\SearchAttributeChecks;
use Harness\Runtime\Feature;
use Harness\Runtime\State;
use Temporal\Client\WorkflowClientInterface;
use Temporal\Workflow\WorkflowInterface;
use Temporal\Workflow\WorkflowMethod;

require_once __DIR__ . '/../common.php';

#[WorkflowInterface]
class FeatureWorkflow
{
    #[WorkflowMethod('SetTypedSearchAttributes')]
    public function run(): void
    {
        // 1. Workflow info
        SearchAttributeChecks::checkWorkflowValues('old', 1);
    }
}

class FeatureChecker
{
    #[Check]
    public static function check(WorkflowClientInterface $client, Feature $feature, State $runtime): void
    {
        $stub = SearchAttributeChecks::start($client, $feature, 'SetTypedSearchAttributes');
        $stub->getResult();
        // 2. Describe; 3. Visibility
        SearchAttributeChecks::checkStage($client, $stub, $runtime->namespace, 'old', 1);
        // 2. History
        $started = [];
        foreach ($client->getWorkflowHistory($stub->getExecution()) as $event) {
            if ($event->hasWorkflowExecutionStartedEventAttributes()) {
                $started[] = $event->getWorkflowExecutionStartedEventAttributes()->getSearchAttributes();
            }
        }
        SearchAttributeChecks::checkStarted($started);
    }
}
