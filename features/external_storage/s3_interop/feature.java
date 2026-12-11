package external_storage.s3_interop;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.google.protobuf.ByteString;
import com.google.protobuf.util.JsonFormat;
import io.temporal.api.common.v1.Payload;
import io.temporal.api.common.v1.Payloads;
import io.temporal.api.history.v1.HistoryEvent;
import io.temporal.api.sdk.v1.ExternalStorageReference;
import io.temporal.api.workflowservice.v1.SignalWorkflowExecutionRequest;
import io.temporal.client.WorkflowClientOptions;
import io.temporal.client.WorkflowOptions;
import io.temporal.common.converter.DataConverter;
import io.temporal.failure.ApplicationFailure;
import io.temporal.payload.storage.ExternalStorage;
import io.temporal.payload.storage.s3driver.S3StorageDriver;
import io.temporal.payload.storage.s3driver.S3StorageDriverClient;
import io.temporal.sdkfeatures.Feature;
import io.temporal.sdkfeatures.Run;
import io.temporal.sdkfeatures.Runner;
import io.temporal.serviceclient.Version;
import io.temporal.workflow.SignalMethod;
import io.temporal.workflow.Workflow;
import io.temporal.workflow.WorkflowInterface;
import io.temporal.workflow.WorkflowMethod;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.math.BigInteger;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.Base64;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.concurrent.CompletableFuture;

@WorkflowInterface
public interface feature extends Feature {
  String BUCKET = "temporal-features";
  String DRIVER_NAME = "aws.s3driver";
  String REFERENCE_TYPE = "temporal.api.sdk.v1.ExternalStorageReference";
  String WORKFLOW_ID = "s3-interop";
  String FOREIGN_SIGNAL = "foreign";
  String DONE_SIGNAL = "done";
  int PAYLOAD_SIZE_THRESHOLD = 1024;
  String NAMESPACE_PLACEHOLDER = "namespace";
  String RECORD_ENV = "TEMPORAL_FEATURES_S3_INTEROP_RECORD";
  String RECORD_PREFIX = "java.";
  String VALUE = "x".repeat(2 * PAYLOAD_SIZE_THRESHOLD);
  FileClient STORE = new FileClient(Impl.temporaryDirectory());

  @WorkflowMethod
  String workflow(String value);

  @SignalMethod(name = FOREIGN_SIGNAL)
  void foreign(String value);

  @SignalMethod(name = DONE_SIGNAL)
  void done(int expected);

  class Impl implements feature {
    private static final ObjectMapper JSON = new ObjectMapper();

    private final List<String> foreign = new ArrayList<>();
    private Integer expected;

    @Override
    public String workflow(String value) {
      Workflow.await(() -> expected != null);
      if (foreign.size() != expected) {
        throw ApplicationFailure.newFailure(
            "received " + foreign.size() + " foreign payloads, expected " + expected, "Mismatch");
      }
      for (var payload : foreign) {
        if (!value.equals(payload)) {
          throw ApplicationFailure.newFailure(
              "a foreign payload differs from the input", "Mismatch");
        }
      }
      return value;
    }

    @Override
    public void foreign(String value) {
      foreign.add(value);
    }

    @Override
    public void done(int expected) {
      this.expected = expected;
    }

    @Override
    public void workflowClientOptions(WorkflowClientOptions.Builder builder) {
      builder.setExternalStorage(
          ExternalStorage.newBuilder()
              .setDriver(S3StorageDriver.newBuilder().setClient(STORE).setBucket(BUCKET).build())
              .setPayloadSizeThreshold(PAYLOAD_SIZE_THRESHOLD)
              .build());
    }

    @Override
    public void workflowOptions(WorkflowOptions.Builder builder) {
      builder.setWorkflowId(WORKFLOW_ID);
    }

    @Override
    public Run execute(Runner runner) throws Exception {
      var records = loadRecords(runner, "");
      var references = new ArrayList<Payload>();
      for (var entry : records.entrySet()) {
        var reference = relocate(entry.getValue().reference, entry.getKey());
        var claim = parseReference(reference).getClaimDataMap();
        STORE.putObject(claim.get("bucket"), claim.get("key"), entry.getValue().object).get();
        references.add(reference);
      }

      var run = runner.executeSingleWorkflow(null, VALUE);

      for (var reference : references) {
        runner
            .service
            .blockingStub()
            .signalWorkflowExecution(
                SignalWorkflowExecutionRequest.newBuilder()
                    .setNamespace(runner.config.namespace)
                    .setWorkflowExecution(run.execution)
                    .setSignalName(FOREIGN_SIGNAL)
                    .setInput(Payloads.newBuilder().addPayloads(reference))
                    .build());
      }
      runner
          .client
          .newUntypedWorkflowStub(run.execution, Optional.empty())
          .signal(DONE_SIGNAL, records.size());
      return run;
    }

    @Override
    public void checkResult(Runner runner, Run run) throws Exception {
      assertEquals(VALUE, runner.waitForRunResult(run, String.class));

      var history = runner.getWorkflowHistory(run);
      var started =
          history.getEventsList().stream()
              .filter(HistoryEvent::hasWorkflowExecutionStartedEventAttributes)
              .findFirst()
              .get()
              .getWorkflowExecutionStartedEventAttributes();
      var completed =
          history.getEventsList().stream()
              .filter(HistoryEvent::hasWorkflowExecutionCompletedEventAttributes)
              .findFirst()
              .get()
              .getWorkflowExecutionCompletedEventAttributes();

      var prefix =
          "v0/ns/"
              + runner.config.namespace
              + "/wt/"
              + started.getWorkflowType().getName()
              + "/wi/"
              + WORKFLOW_ID;
      var input = started.getInput().getPayloads(0);
      var object = checkReference(input, prefix + "/ri/null/d/sha256/");
      checkReference(
          completed.getResult().getPayloads(0),
          prefix + "/ri/" + run.execution.getRunId() + "/d/sha256/");

      var scrubbed =
          input.getData().toStringUtf8().replace(runner.config.namespace, NAMESPACE_PLACEHOLDER);
      var current =
          new Record(input.toBuilder().setData(ByteString.copyFromUtf8(scrubbed)).build(), object);
      if (System.getenv(RECORD_ENV) != null) {
        saveRecord(runner, current);
        return;
      }
      for (var entry : loadRecords(runner, RECORD_PREFIX).entrySet()) {
        var name = entry.getKey();
        var record = entry.getValue();
        assertEquals(
            record.reference.getMetadataMap(),
            current.reference.getMetadataMap(),
            "metadata differs from " + name);
        assertEquals(
            parseReference(record.reference),
            parseReference(current.reference),
            "reference differs from " + name);
        assertEquals(
            record.reference.getExternalPayloadsList(),
            current.reference.getExternalPayloadsList(),
            "external payloads differ from " + name);
        assertArrayEquals(record.object, current.object, "object differs from " + name);
      }
    }

    private static byte[] checkReference(Payload payload, String keyPrefix) throws Exception {
      assertEquals("json/protobuf", payload.getMetadataOrThrow("encoding").toStringUtf8());
      assertEquals(REFERENCE_TYPE, payload.getMetadataOrThrow("messageType").toStringUtf8());

      var reference = parseReference(payload);
      var claim = reference.getClaimDataMap();
      assertEquals(DRIVER_NAME, reference.getDriverName());
      assertEquals(BUCKET, claim.get("bucket"));
      assertEquals("sha256", claim.get("hash_algorithm"));
      assertEquals(keyPrefix + claim.get("hash_value"), claim.get("key"));

      var object = STORE.getObject(BUCKET, claim.get("key")).get();
      var digest = MessageDigest.getInstance("SHA-256").digest(object);
      assertEquals(claim.get("hash_value"), String.format("%064x", new BigInteger(1, digest)));
      assertEquals(
          VALUE,
          DataConverter.getDefaultInstance()
              .fromPayload(Payload.parseFrom(object), String.class, String.class));
      return object;
    }

    private static Payload relocate(Payload reference, String name) {
      var namespace = "/ns/" + NAMESPACE_PLACEHOLDER + "/";
      var relocated =
          reference
              .getData()
              .toStringUtf8()
              .replace(
                  namespace, "/ns/" + name.substring(0, name.length() - ".json".length()) + "/");
      return reference.toBuilder().setData(ByteString.copyFromUtf8(relocated)).build();
    }

    private static ExternalStorageReference parseReference(Payload payload) throws Exception {
      var reference = ExternalStorageReference.newBuilder();
      JsonFormat.parser()
          .ignoringUnknownFields()
          .merge(payload.getData().toString(StandardCharsets.UTF_8), reference);
      return reference.build();
    }

    private static Path dataDir(Runner runner) {
      return Paths.get(
          System.getProperty("user.dir"), "..", "features", runner.featureInfo.dir, "data");
    }

    private static void saveRecord(Runner runner, Record record) throws Exception {
      var node = JSON.createObjectNode();
      node.set("reference", JSON.readTree(JsonFormat.printer().print(record.reference)));
      node.put("object", Base64.getEncoder().encodeToString(record.object));
      Files.writeString(
          dataDir(runner).resolve(RECORD_PREFIX + Version.LIBRARY_VERSION + ".json"),
          JSON.writerWithDefaultPrettyPrinter().writeValueAsString(node) + "\n");
    }

    private static Map<String, Record> loadRecords(Runner runner, String prefix) throws Exception {
      var records = new LinkedHashMap<String, Record>();
      try (var files = Files.newDirectoryStream(dataDir(runner), prefix + "*.json")) {
        for (var file : files) {
          var node = JSON.readTree(file.toFile());
          var reference = Payload.newBuilder();
          JsonFormat.parser().merge(node.get("reference").toString(), reference);
          records.put(
              file.getFileName().toString(),
              new Record(
                  reference.build(), Base64.getDecoder().decode(node.get("object").asText())));
        }
      }
      return records;
    }

    private static Path temporaryDirectory() {
      try {
        return Files.createTempDirectory("s3-interop-");
      } catch (IOException e) {
        throw new UncheckedIOException(e);
      }
    }
  }

  class Record {
    final Payload reference;
    final byte[] object;

    Record(Payload reference, byte[] object) {
      this.reference = reference;
      this.object = object;
    }
  }

  class FileClient implements S3StorageDriverClient {
    private final Path root;

    FileClient(Path root) {
      this.root = root;
    }

    @Override
    public CompletableFuture<Void> putObject(String bucket, String key, byte[] data) {
      try {
        var file = root.resolve(bucket).resolve(key);
        Files.createDirectories(file.getParent());
        Files.write(file, data);
        return CompletableFuture.completedFuture(null);
      } catch (IOException e) {
        return CompletableFuture.failedFuture(e);
      }
    }

    @Override
    public CompletableFuture<Boolean> objectExists(String bucket, String key) {
      return CompletableFuture.completedFuture(Files.exists(root.resolve(bucket).resolve(key)));
    }

    @Override
    public CompletableFuture<byte[]> getObject(String bucket, String key) {
      try {
        return CompletableFuture.completedFuture(
            Files.readAllBytes(root.resolve(bucket).resolve(key)));
      } catch (IOException e) {
        return CompletableFuture.failedFuture(e);
      }
    }
  }
}
