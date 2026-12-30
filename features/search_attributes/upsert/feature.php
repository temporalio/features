<?php

declare(strict_types=1);

namespace Harness\Feature\SearchAttributes\Upsert;

use Harness\Attribute\Check;
use Harness\Feature\SearchAttributes\SearchAttributeChecks;
use Harness\Runtime\Feature;
use Harness\Runtime\State;
use Temporal\Client\WorkflowClientInterface;
use Temporal\Workflow\WorkflowInterface;
use Temporal\Workflow\WorkflowMethod;
use Temporal\Common\SearchAttributes\SearchAttributeKey;
use Temporal\DataConverter\DataConverter;
use Temporal\DataConverter\Type;
use Temporal\Workflow;
use Temporal\Workflow\SignalMethod;
use Temporal\Workflow\UpdateMethod;
use Webmozart\Assert\Assert;

require_once __DIR__ . '/../common.php';

#[WorkflowInterface]
class FeatureWorkflow
{
    private bool $finished = false;

    #[WorkflowMethod('UpsertTypedSearchAttributes')]
    public function run(): \Generator
    {
        SearchAttributeChecks::checkWorkflowValues('old', 1);
        // Keep the run open so the close record cannot mask an unindexed unset.
        yield Workflow::await(fn(): bool => $this->finished);
    }

    #[UpdateMethod('change')]
    public function change(bool $unset): void
    {
        $keyword = SearchAttributeKey::forKeyword('FeaturesKeyword');
        $number = SearchAttributeKey::forInteger('FeaturesInt');
        if ($unset) {
            // 2. Unset
            Workflow::upsertTypedSearchAttributes($keyword->valueUnset(), $number->valueUnset());
            SearchAttributeChecks::checkWorkflowValues(null, null);
        } else {
            // 1. Overwrite
            Workflow::upsertTypedSearchAttributes($keyword->valueSet('new'));
            SearchAttributeChecks::checkWorkflowValues('new', 1);
        }
    }

    #[SignalMethod('finish')]
    public function finish(): void
    {
        $this->finished = true;
    }
}

class FeatureChecker
{
    #[Check]
    public static function check(WorkflowClientInterface $client, Feature $feature, State $runtime): void
    {
        $stub = SearchAttributeChecks::start($client, $feature, 'UpsertTypedSearchAttributes');
        SearchAttributeChecks::checkStage($client, $stub, $runtime->namespace, 'old', 1);
        // 1. Overwrite
        $stub->update('change', false);
        SearchAttributeChecks::checkStage($client, $stub, $runtime->namespace, 'new', 1);
        // 2. Unset while running
        $stub->update('change', true);
        SearchAttributeChecks::checkStage($client, $stub, $runtime->namespace, null, null);
        // Signal only after Visibility shows both keys unset on the running execution.
        $stub->signal('finish');
        $stub->getResult();
        // 3. History
        $updates = [];
        $started = [];
        foreach ($client->getWorkflowHistory($stub->getExecution()) as $event) {
            if ($event->hasWorkflowExecutionStartedEventAttributes()) {
                $started[] = $event->getWorkflowExecutionStartedEventAttributes()->getSearchAttributes();
            }
            if ($event->hasUpsertWorkflowSearchAttributesEventAttributes()) {
                $updates[] = $event->getUpsertWorkflowSearchAttributesEventAttributes()->getSearchAttributes();
            }
        }
        SearchAttributeChecks::checkStarted($started);
        Assert::count($updates, 2);
        $overwrite = $updates[0]->getIndexedFields();
        Assert::false(isset($overwrite['FeaturesInt']));
        Assert::true(isset($overwrite['FeaturesKeyword']));
        Assert::same(DataConverter::createDefault()->fromPayload($overwrite['FeaturesKeyword'], Type::TYPE_ANY), 'new');
        SearchAttributeChecks::checkPayloads($updates[1], null, null);
    }
}
