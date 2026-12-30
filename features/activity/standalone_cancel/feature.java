package activity.standalone_cancel;

import io.temporal.activity.Activity;
import io.temporal.activity.ActivityInterface;
import io.temporal.activity.ActivityMethod;
import io.temporal.api.enums.v1.ActivityExecutionStatus;
import io.temporal.client.ActivityClient;
import io.temporal.client.ActivityClientOptions;
import io.temporal.client.ActivityFailedException;
import io.temporal.client.StartActivityOptions;
import io.temporal.common.RetryOptions;
import io.temporal.failure.CanceledFailure;
import io.temporal.sdkfeatures.Feature;
import io.temporal.sdkfeatures.Run;
import io.temporal.sdkfeatures.Runner;
import io.temporal.sdkfeatures.SimpleWorkflow;
import java.time.Duration;
import java.util.UUID;
import org.junit.jupiter.api.Assertions;

@ActivityInterface
public interface feature extends Feature, SimpleWorkflow {
  @ActivityMethod
  void heartbeatUntilCanceled();

  class Impl implements feature {
    @Override
    public void workflow() {}

    @Override
    public void heartbeatUntilCanceled() {
      while (true) {
        Activity.getExecutionContext().heartbeat("running");
        try {
          Thread.sleep(100);
        } catch (InterruptedException e) {
          Thread.currentThread().interrupt();
          throw Activity.wrap(e);
        }
      }
    }

    @Override
    public Run execute(Runner runner) throws InterruptedException {
      var client =
          ActivityClient.newInstance(
              runner.service,
              ActivityClientOptions.newBuilder().setNamespace(runner.config.namespace).build());

      // 1. Start the heartbeating standalone activity.
      var handle =
          client.start(
              feature.class,
              feature::heartbeatUntilCanceled,
              StartActivityOptions.newBuilder()
                  .setId(UUID.randomUUID().toString())
                  .setTaskQueue(runner.config.taskQueue)
                  .setStartToCloseTimeout(Duration.ofMinutes(1))
                  .setHeartbeatTimeout(Duration.ofSeconds(5))
                  .setRetryOptions(RetryOptions.newBuilder().setMaximumAttempts(1).build())
                  .build());

      // 2. Wait for a recorded heartbeat from the running activity.
      long deadline = System.nanoTime() + Duration.ofSeconds(30).toNanos();
      while (true) {
        Assertions.assertTrue(
            System.nanoTime() - deadline < 0,
            "Activity did not record a heartbeat before the deadline");
        var desc = handle.describe();
        if (desc.getStatus() == ActivityExecutionStatus.ACTIVITY_EXECUTION_STATUS_RUNNING
            && desc.getTotalHeartbeatCount() > 0) {
          break;
        }
        Thread.sleep(100);
      }

      // 3. Cancel the activity through its handle.
      handle.cancel();

      // 4. Assert the handle result fails with cancellation.
      var error = Assertions.assertThrows(ActivityFailedException.class, () -> handle.getResult());
      Assertions.assertInstanceOf(CanceledFailure.class, error.getCause());

      // 5. Assert the terminal status is Canceled.
      Assertions.assertEquals(
          ActivityExecutionStatus.ACTIVITY_EXECUTION_STATUS_CANCELED,
          handle.describe().getStatus());
      return null;
    }
  }
}
