package local_activity.backoff_with_persistent_timer;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import io.temporal.activity.Activity;
import io.temporal.activity.ActivityInterface;
import io.temporal.activity.LocalActivityOptions;
import io.temporal.common.RetryOptions;
import io.temporal.failure.ApplicationFailure;
import io.temporal.sdkfeatures.Feature;
import io.temporal.sdkfeatures.Run;
import io.temporal.sdkfeatures.Runner;
import io.temporal.worker.Worker;
import io.temporal.workflow.Workflow;
import io.temporal.workflow.WorkflowInterface;
import io.temporal.workflow.WorkflowMethod;
import java.time.Duration;

@WorkflowInterface
public interface feature extends Feature {
  Duration RETRY_BACKOFF = Duration.ofSeconds(4);

  @WorkflowMethod
  int workflow();

  @ActivityInterface
  interface Activities {
    int failOnce();
  }

  class Impl implements feature {
    @Override
    public void prepareWorker(Worker worker) {
      worker.registerActivitiesImplementations(new FailOnceActivity());
    }

    @Override
    public int workflow() {
      var activities =
          Workflow.newLocalActivityStub(
              Activities.class,
              LocalActivityOptions.newBuilder()
                  .setScheduleToCloseTimeout(Duration.ofMinutes(1))
                  .setLocalRetryThreshold(Duration.ofSeconds(1))
                  .setRetryOptions(
                      RetryOptions.newBuilder()
                          .setInitialInterval(RETRY_BACKOFF)
                          .setMaximumAttempts(2)
                          .build())
                  .build());
      return activities.failOnce();
    }

    @Override
    public void checkResult(Runner runner, Run run) throws Exception {
      assertEquals(2, runner.waitForRunResult(run, Integer.class));
      var events = runner.getWorkflowHistory(run).getEventsList();
      var marker =
          events.stream()
              .map(event -> event.getMarkerRecordedEventAttributes())
              .filter(attrs -> attrs.getMarkerName().equals("LocalActivity") && attrs.hasFailure())
              .findFirst()
              .orElseThrow(
                  () -> new AssertionError("no local activity failure marker recorded in history"));
      var timer =
          events.stream()
              .filter(
                  event -> {
                    var attrs = event.getTimerStartedEventAttributes();
                    var timeout = attrs.getStartToFireTimeout();
                    return timeout.getSeconds() == RETRY_BACKOFF.getSeconds()
                        && timeout.getNanos() == 0
                        && attrs.getWorkflowTaskCompletedEventId()
                            == marker.getWorkflowTaskCompletedEventId();
                  })
              .findFirst()
              .orElseThrow(
                  () ->
                      new AssertionError(
                          "no retry backoff timer started in the same workflow task as the failure marker"));
      assertTrue(
          events.stream()
              .anyMatch(
                  event ->
                      event.getTimerFiredEventAttributes().getStartedEventId()
                          == timer.getEventId()),
          "retry backoff timer did not fire");
    }
  }

  class FailOnceActivity implements Activities {
    @Override
    public int failOnce() {
      var attempt = Activity.getExecutionContext().getInfo().getAttempt();
      if (attempt == 1) {
        throw ApplicationFailure.newFailure("first attempt fails", "FirstAttempt");
      }
      return attempt;
    }
  }
}
