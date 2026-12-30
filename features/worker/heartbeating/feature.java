package worker.heartbeating;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import io.temporal.api.workflowservice.v1.DescribeWorkerRequest;
import io.temporal.api.workflowservice.v1.ListWorkersRequest;
import io.temporal.client.WorkflowClientOptions;
import io.temporal.sdkfeatures.Feature;
import io.temporal.sdkfeatures.Run;
import io.temporal.sdkfeatures.Runner;
import io.temporal.workflow.WorkflowInterface;
import io.temporal.workflow.WorkflowMethod;
import java.time.Duration;
import java.time.Instant;
import java.util.concurrent.TimeUnit;

public interface feature extends Feature {
  @WorkflowInterface
  interface NoopWorkflow {
    @WorkflowMethod
    void workflow();
  }

  class Impl implements feature, NoopWorkflow {
    @Override
    public void workflowClientOptions(WorkflowClientOptions.Builder builder) {
      builder.setWorkerHeartbeatInterval(Duration.ofSeconds(1));
    }

    @Override
    public void workflow() {}

    @Override
    @SuppressWarnings("deprecation")
    public Run execute(Runner runner) throws Exception {
      var service = runner.client.getWorkflowServiceStubs().blockingStub();
      var namespace = runner.client.getOptions().getNamespace();
      var queue = runner.config.taskQueue;
      var list =
          ListWorkersRequest.newBuilder()
              .setNamespace(namespace)
              .setQuery("TaskQueue=\"" + queue + "\"")
              .build();
      var deadline = System.nanoTime() + Duration.ofSeconds(30).toNanos();
      String instanceKey = null;
      Instant firstHeartbeat = null;
      while (System.nanoTime() < deadline) {
        // 1. List workers
        if (instanceKey == null) {
          var response =
              service
                  .withDeadlineAfter(deadline - System.nanoTime(), TimeUnit.NANOSECONDS)
                  .listWorkers(list);
          for (var info : response.getWorkersInfoList()) {
            var heartbeat = info.getWorkerHeartbeat();
            if (queue.equals(heartbeat.getTaskQueue())) {
              instanceKey = heartbeat.getWorkerInstanceKey();
              assertFalse(instanceKey.isEmpty(), "listed worker has no instance key");
              break;
            }
          }
        }
        // 2. Describe the worker
        if (instanceKey != null) {
          var response =
              service
                  .withDeadlineAfter(deadline - System.nanoTime(), TimeUnit.NANOSECONDS)
                  .describeWorker(
                      DescribeWorkerRequest.newBuilder()
                          .setNamespace(namespace)
                          .setWorkerInstanceKey(instanceKey)
                          .build());
          var heartbeat = response.getWorkerInfo().getWorkerHeartbeat();
          assertEquals(instanceKey, heartbeat.getWorkerInstanceKey());
          assertEquals(queue, heartbeat.getTaskQueue());
          assertTrue(heartbeat.hasHeartbeatTime(), "described worker has no heartbeat timestamp");
          var timestamp = heartbeat.getHeartbeatTime();
          var time = Instant.ofEpochSecond(timestamp.getSeconds(), timestamp.getNanos());
          // 3. Recurring heartbeat
          if (firstHeartbeat == null) {
            firstHeartbeat = time;
          } else if (time.isAfter(firstHeartbeat)) {
            return null;
          }
        }
        Thread.sleep(250);
      }
      throw new AssertionError(
          "Timed out waiting for recurring heartbeat on "
              + queue
              + " (instance "
              + instanceKey
              + ")");
    }
  }
}
