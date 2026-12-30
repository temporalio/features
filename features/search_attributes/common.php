<?php

declare(strict_types=1);

namespace Harness\Feature\SearchAttributes;

use Harness\Runtime\Feature;
use Ramsey\Uuid\Uuid;
use Temporal\Api\Common\V1\SearchAttributes;
use Temporal\Api\Workflowservice\V1\DescribeWorkflowExecutionRequest;
use Temporal\Api\Workflowservice\V1\ListWorkflowExecutionsRequest;
use Temporal\Client\GRPC\Context;
use Temporal\Client\WorkflowClientInterface;
use Temporal\Client\WorkflowOptions;
use Temporal\Client\WorkflowStubInterface;
use Temporal\Common\SearchAttributes\SearchAttributeKey;
use Temporal\Common\TypedSearchAttributes;
use Temporal\DataConverter\DataConverter;
use Temporal\DataConverter\Type;
use Temporal\Workflow;
use Webmozart\Assert\Assert;

final class SearchAttributeChecks
{
    public static function checkWorkflowValues(?string $keyword, ?int $number): void
    {
        $attrs = Workflow::getInfo()->typedSearchAttributes;
        Assert::same($attrs->get(SearchAttributeKey::forKeyword('FeaturesKeyword')), $keyword);
        Assert::same($attrs->get(SearchAttributeKey::forInteger('FeaturesInt')), $number);
    }

    public static function start(
        WorkflowClientInterface $client,
        Feature $feature,
        string $workflowType,
    ): WorkflowStubInterface {
        $attrs = TypedSearchAttributes::empty()
            ->withValue(SearchAttributeKey::forKeyword('FeaturesKeyword'), 'old')
            ->withValue(SearchAttributeKey::forInteger('FeaturesInt'), 1);
        $stub = $client->newUntypedWorkflowStub(
            $workflowType,
            WorkflowOptions::new()
                ->withWorkflowId(Uuid::uuid4()->toString())
                ->withTaskQueue($feature->taskQueue)
                ->withWorkflowExecutionTimeout(60)
                ->withTypedSearchAttributes($attrs),
        );
        $client->start($stub);
        return $stub;
    }

    public static function checkStarted(array $started): void
    {
        Assert::count($started, 1);
        self::checkPayloads($started[0], 'old', 1);
    }

    public static function checkStage(
        WorkflowClientInterface $client,
        WorkflowStubInterface $stub,
        string $namespace,
        ?string $keyword,
        ?int $number,
    ): void {
        $exec = $stub->getExecution();
        $service = $client->getServiceClient();
        $description = $service->DescribeWorkflowExecution((new DescribeWorkflowExecutionRequest())
            ->setNamespace($namespace)
            ->setExecution($exec->toProtoWorkflowExecution()));
        $attrs = $description->getWorkflowExecutionInfo()->getSearchAttributes();
        if ($keyword === null) {
            $fields = $attrs?->getIndexedFields();
            Assert::false(isset($fields['FeaturesKeyword']));
            Assert::false(isset($fields['FeaturesInt']));
            $predicate = "FeaturesKeyword IS NULL AND FeaturesInt IS NULL AND ExecutionStatus = 'Running'";
        } else {
            self::checkPayloads($attrs, $keyword, $number);
            $predicate = "FeaturesKeyword = '$keyword' AND FeaturesInt = $number";
        }

        $query = "WorkflowId = '{$exec->getID()}' AND $predicate";
        $request = (new ListWorkflowExecutionsRequest())->setNamespace($namespace)->setQuery($query);
        $deadline = new \DateTimeImmutable('+10 seconds');
        $context = Context::default()->withDeadline($deadline);
        while (new \DateTimeImmutable() < $deadline) {
            $response = $service->ListWorkflowExecutions($request, $context);
            foreach ($response->getExecutions() as $item) {
                if ($item->getExecution()->getRunId() === $exec->getRunID()) {
                    return;
                }
            }
            \usleep(100_000);
        }
        throw new \RuntimeException("Visibility did not find the run: $query");
    }

    public static function checkPayloads(?SearchAttributes $attrs, ?string $keyword, ?int $number): void
    {
        $fields = $attrs?->getIndexedFields();
        $converter = DataConverter::createDefault();
        foreach (['FeaturesKeyword' => $keyword, 'FeaturesInt' => $number] as $name => $value) {
            Assert::true(isset($fields[$name]), "Missing search attribute $name");
            Assert::same($converter->fromPayload($fields[$name], Type::TYPE_ANY), $value);
        }
    }
}
