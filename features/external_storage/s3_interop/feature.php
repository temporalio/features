<?php

declare(strict_types=1);

namespace Harness\Feature\ExternalStorage\S3Interop;

use Aws\S3\S3Client;
use Composer\InstalledVersions;
use Harness\Attribute\Check;
use Harness\Exception\SkipTest;
use Harness\Runtime\Feature;
use Harness\Runtime\State;
use Temporal\Api\Common\V1\Payload;
use Temporal\Api\Common\V1\Payloads;
use Temporal\Api\Common\V1\WorkflowExecution;
use Temporal\Api\Sdk\V1\ExternalStorageReference;
use Temporal\Api\Workflowservice\V1\GetWorkflowExecutionHistoryRequest;
use Temporal\Api\Workflowservice\V1\SignalWorkflowExecutionRequest;
use Temporal\Client\ClientOptions;
use Temporal\Client\GRPC\ServiceClientInterface;
use Temporal\Client\WorkflowClient;
use Temporal\Client\WorkflowOptions;
use Temporal\DataConverter\DataConverter;
use Temporal\DataConverter\ExternalStorage\ExternalStorageOptions;
use Temporal\DataConverter\ExternalStorage\S3\AwsS3Client;
use Temporal\DataConverter\ExternalStorage\S3\S3StorageDriver;
use Temporal\Exception\Failure\ApplicationFailure;
use Temporal\Workflow;
use Temporal\Workflow\SignalMethod;
use Temporal\Workflow\WorkflowInterface;
use Temporal\Workflow\WorkflowMethod;
use Webmozart\Assert\Assert;

const DRIVER_NAME = 'aws.s3driver';
const REFERENCE_TYPE = 'temporal.api.sdk.v1.ExternalStorageReference';
const REFERENCE_MARKER = '__temporal_external_storage_reference';
const WORKFLOW_ID = 's3-interop';
const FOREIGN_SIGNAL = 'foreign';
const DONE_SIGNAL = 'done';
const PAYLOAD_SIZE_THRESHOLD = 1024;
const NAMESPACE_PLACEHOLDER = 'namespace';
const RECORD_ENV = 'TEMPORAL_FEATURES_S3_INTEROP_RECORD';
const RECORD_PREFIX = 'php.';
const DATA_DIR = __DIR__ . '/data';
\define(__NAMESPACE__ . '\VALUE', \str_repeat('x', 2 * PAYLOAD_SIZE_THRESHOLD));

#[WorkflowInterface]
class FeatureWorkflow
{
    /** @var list<string> */
    private array $foreign = [];
    private ?int $expected = null;

    #[WorkflowMethod('Workflow')]
    public function run(string $value)
    {
        yield Workflow::await(fn(): bool => $this->expected !== null);
        if (\count($this->foreign) !== $this->expected) {
            throw new ApplicationFailure(
                \sprintf('received %d foreign payloads, expected %d', \count($this->foreign), $this->expected),
                'Mismatch',
                true,
            );
        }

        foreach ($this->foreign as $payload) {
            if ($payload !== $value) {
                throw new ApplicationFailure('a foreign payload differs from the input', 'Mismatch', true);
            }
        }

        return $value;
    }

    #[SignalMethod(FOREIGN_SIGNAL)]
    public function foreign(string $value): void
    {
        $this->foreign[] = $value;
    }

    #[SignalMethod(DONE_SIGNAL)]
    public function done(int $expected): void
    {
        $this->expected = $expected;
    }
}

class FeatureChecker
{
    #[Check]
    public static function check(ServiceClientInterface $serviceClient, State $runtime, Feature $feature): void
    {
        $bucket = (string) \getenv('TEMPORAL_FEATURES_S3_BUCKET');
        if ($bucket === '') {
            throw new SkipTest('TEMPORAL_FEATURES_S3_BUCKET is not set');
        }

        $s3 = self::s3Client();
        $references = [];
        foreach (self::loadRecords('') as $name => [$reference, $object]) {
            $reference = self::relocate($reference, $name);
            $claim = \iterator_to_array(self::parseReference($reference)->getClaimData());
            $s3->putObject(['Bucket' => $claim['bucket'], 'Key' => $claim['key'], 'Body' => $object]);
            $references[] = $reference;
        }

        $client = WorkflowClient::create(
            $serviceClient,
            (new ClientOptions())
                ->withNamespace($runtime->namespace)
                ->withExternalStorage(new ExternalStorageOptions(
                    [new S3StorageDriver(new AwsS3Client($s3), $bucket)],
                    payloadSizeThreshold: PAYLOAD_SIZE_THRESHOLD,
                )),
        );
        $stub = $client->newUntypedWorkflowStub(
            'Workflow',
            WorkflowOptions::new()
                ->withWorkflowId(WORKFLOW_ID)
                ->withTaskQueue($feature->taskQueue)
                ->withWorkflowExecutionTimeout('1 minute'),
        );
        $client->start($stub, VALUE);
        $execution = new WorkflowExecution([
            'workflow_id' => $stub->getExecution()->getID(),
            'run_id' => (string) $stub->getExecution()->getRunID(),
        ]);

        foreach ($references as $reference) {
            $serviceClient->SignalWorkflowExecution(
                (new SignalWorkflowExecutionRequest())
                    ->setNamespace($runtime->namespace)
                    ->setWorkflowExecution($execution)
                    ->setSignalName(FOREIGN_SIGNAL)
                    ->setInput(new Payloads(['payloads' => [$reference]])),
            );
        }
        $stub->signal(DONE_SIGNAL, \count($references));

        Assert::same($stub->getResult('string'), VALUE);

        $history = $serviceClient->GetWorkflowExecutionHistory(
            (new GetWorkflowExecutionHistoryRequest())
                ->setNamespace($runtime->namespace)
                ->setExecution($execution),
        )->getHistory();
        $started = $completed = null;
        foreach ($history->getEvents() as $event) {
            $started ??= $event->getWorkflowExecutionStartedEventAttributes();
            $completed ??= $event->getWorkflowExecutionCompletedEventAttributes();
        }
        Assert::notNull($started);
        Assert::notNull($completed);

        $prefix = \sprintf('v0/ns/%s/wt/%s/wi/%s', $runtime->namespace, $started->getWorkflowType()->getName(), WORKFLOW_ID);
        $input = $started->getInput()->getPayloads()[0];
        Assert::same($input->getMetadata()[REFERENCE_MARKER], 'true');
        $object = self::checkReference($s3, $input, $bucket, $prefix . '/ri/null/d/sha256/');
        self::checkReference(
            $s3,
            $completed->getResult()->getPayloads()[0],
            $bucket,
            $prefix . '/ri/' . $execution->getRunId() . '/d/sha256/',
        );

        $current = clone $input;
        $current->setData(\str_replace($runtime->namespace, NAMESPACE_PLACEHOLDER, $input->getData()));
        if (\getenv(RECORD_ENV) !== false) {
            self::saveRecord($current, $object);
            return;
        }

        foreach (self::loadRecords(RECORD_PREFIX) as $name => [$reference, $recordedObject]) {
            Assert::same(self::metadata($reference), self::metadata($current), "metadata differs from $name");
            Assert::same(self::referenceData($reference), self::referenceData($current), "reference differs from $name");
            Assert::same(
                self::externalPayloadSizes($reference),
                self::externalPayloadSizes($current),
                "external payloads differ from $name",
            );
            Assert::same($recordedObject, $object, "object differs from $name");
        }
    }

    private static function checkReference(S3Client $s3, Payload $payload, string $bucket, string $keyPrefix): string
    {
        Assert::same($payload->getMetadata()['encoding'], 'json/protobuf');
        Assert::same($payload->getMetadata()['messageType'], REFERENCE_TYPE);

        $reference = self::parseReference($payload);
        Assert::same($reference->getDriverName(), DRIVER_NAME);
        $claim = \iterator_to_array($reference->getClaimData());
        Assert::same($claim['bucket'], $bucket);
        Assert::same($claim['hash_algorithm'], 'sha256');
        Assert::same($claim['key'], $keyPrefix . $claim['hash_value']);

        $object = (string) $s3->getObject(['Bucket' => $bucket, 'Key' => $claim['key']])['Body'];
        Assert::same(\hash('sha256', $object), $claim['hash_value']);
        $stored = new Payload();
        $stored->mergeFromString($object);
        Assert::same(DataConverter::createDefault()->fromPayload($stored, 'string'), VALUE);

        return $object;
    }

    private static function relocate(Payload $reference, string $name): Payload
    {
        $relocated = clone $reference;
        $relocated->setData(\str_replace(
            '/ns/' . NAMESPACE_PLACEHOLDER . '/',
            '/ns/' . \basename($name, '.json') . '/',
            $reference->getData(),
        ));

        return $relocated;
    }

    private static function parseReference(Payload $payload): ExternalStorageReference
    {
        $reference = new ExternalStorageReference();
        $reference->mergeFromJsonString($payload->getData(), true);

        return $reference;
    }

    /**
     * @return array<string, string>
     */
    private static function metadata(Payload $payload): array
    {
        $metadata = \iterator_to_array($payload->getMetadata());
        \ksort($metadata);

        return $metadata;
    }

    /**
     * @return array{string, array<string, string>}
     */
    private static function referenceData(Payload $payload): array
    {
        $reference = self::parseReference($payload);
        $claim = \iterator_to_array($reference->getClaimData());
        \ksort($claim);

        return [$reference->getDriverName(), $claim];
    }

    /**
     * @return list<int>
     */
    private static function externalPayloadSizes(Payload $payload): array
    {
        $sizes = [];
        foreach ($payload->getExternalPayloads() as $details) {
            $sizes[] = (int) $details->getSizeBytes();
        }

        return $sizes;
    }

    private static function saveRecord(Payload $reference, string $object): void
    {
        $version = \ltrim((string) InstalledVersions::getPrettyVersion('temporal/sdk'), 'v');
        $content = \json_encode(
            [
                'reference' => \json_decode($reference->serializeToJsonString(), true, flags: \JSON_THROW_ON_ERROR),
                'object' => \base64_encode($object),
            ],
            \JSON_PRETTY_PRINT | \JSON_UNESCAPED_SLASHES | \JSON_THROW_ON_ERROR,
        );
        \file_put_contents(DATA_DIR . '/' . RECORD_PREFIX . $version . '.json', $content . "\n");
    }

    /**
     * @return array<string, array{Payload, string}>
     */
    private static function loadRecords(string $prefix): array
    {
        $records = [];
        foreach (\glob(DATA_DIR . '/' . $prefix . '*.json') ?: [] as $file) {
            $content = \json_decode((string) \file_get_contents($file), true, flags: \JSON_THROW_ON_ERROR);
            $reference = new Payload();
            $reference->mergeFromJsonString(\json_encode($content['reference'], \JSON_THROW_ON_ERROR));
            $records[\basename($file)] = [$reference, \base64_decode($content['object'])];
        }

        return $records;
    }

    private static function s3Client(): S3Client
    {
        $config = [
            'region' => \getenv('AWS_REGION') ?: 'us-east-1',
            'version' => 'latest',
        ];
        $endpoint = (string) \getenv('TEMPORAL_FEATURES_S3_ENDPOINT');
        if ($endpoint !== '') {
            $config['endpoint'] = $endpoint;
            $config['use_path_style_endpoint'] = true;
        }

        return new S3Client($config);
    }
}
