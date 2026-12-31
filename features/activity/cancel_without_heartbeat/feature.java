package activity.cancel_without_heartbeat;

import io.temporal.activity.Activity;
import io.temporal.activity.ActivityCancellationType;
import io.temporal.activity.ActivityInterface;
import io.temporal.client.ActivityCanceledException;
import io.temporal.client.WorkflowClientOptions;
import io.temporal.client.WorkflowTargetOptions;
import io.temporal.common.RetryOptions;
import io.temporal.failure.ActivityFailure;
import io.temporal.failure.ApplicationFailure;
import io.temporal.failure.CanceledFailure;
import io.temporal.sdkfeatures.Feature;
import io.temporal.sdkfeatures.SimpleWorkflow;
import io.temporal.workflow.Async;
import io.temporal.workflow.Promise;
import io.temporal.workflow.SignalMethod;
import io.temporal.workflow.Workflow;
import java.time.Duration;
import java.util.concurrent.CompletionException;
import java.util.concurrent.atomic.AtomicReference;

@ActivityInterface
public interface feature extends Feature, SimpleWorkflow {
  @SignalMethod
  void activityStarted();

  @SignalMethod
  void activityCanceled();

  void waitForCancellation();

  class Impl implements feature {
    private boolean started;
    private boolean canceled;

    @Override
    public void workflowClientOptions(WorkflowClientOptions.Builder builder) {
      builder.setWorkerHeartbeatInterval(Duration.ofSeconds(1));
    }

    @Override
    public void workflow() {
      var activity =
          activities(
              feature.class,
              builder ->
                  builder
                      .setStartToCloseTimeout(Duration.ofSeconds(30))
                      .setRetryOptions(RetryOptions.newBuilder().setMaximumAttempts(1).build())
                      .setDisableEagerExecution(true)
                      .setCancellationType(ActivityCancellationType.WAIT_CANCELLATION_COMPLETED));
      var result = new AtomicReference<Promise<Void>>();
      var scope =
          Workflow.newCancellationScope(
              () -> result.set(Async.procedure(activity::waitForCancellation)));
      scope.run();
      Workflow.await(() -> started);
      scope.cancel();
      try {
        result.get().get();
        throw ApplicationFailure.newNonRetryableFailure(
            "Expected activity cancellation error", "MissingCancellation");
      } catch (ActivityFailure e) {
        if (!(e.getCause() instanceof CanceledFailure)) {
          throw e;
        }
      }
      if (!Workflow.await(Duration.ofSeconds(5), () -> canceled)) {
        throw ApplicationFailure.newNonRetryableFailure(
            "Activity did not acknowledge cancellation", "MissingCancellation");
      }
    }

    @Override
    public void activityStarted() {
      started = true;
    }

    @Override
    public void activityCanceled() {
      canceled = true;
    }

    @Override
    public void waitForCancellation() {
      var context = Activity.getExecutionContext();
      var info = context.getInfo();
      var workflow =
          context
              .getWorkflowClient()
              .newWorkflowStub(
                  feature.class,
                  WorkflowTargetOptions.newBuilder()
                      .setWorkflowId(info.getWorkflowId())
                      .setRunId(info.getRunId())
                      .build());
      workflow.activityStarted();
      try {
        context.getCancellationToken().getCancellationFuture().join();
      } catch (CompletionException e) {
        if (e.getCause() instanceof ActivityCanceledException) {
          workflow.activityCanceled();
          throw (ActivityCanceledException) e.getCause();
        }
        throw e;
      }
    }
  }
}
