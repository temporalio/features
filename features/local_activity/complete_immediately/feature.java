package local_activity.complete_immediately;

import static org.junit.jupiter.api.Assertions.assertEquals;

import io.temporal.activity.ActivityInterface;
import io.temporal.activity.LocalActivityOptions;
import io.temporal.api.history.v1.HistoryEvent;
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
  @WorkflowMethod
  String workflow();

  @ActivityInterface
  interface Activities {
    String echo();
  }

  class Impl implements feature {
    @Override
    public void prepareWorker(Worker worker) {
      worker.registerActivitiesImplementations(new EchoActivity());
    }

    @Override
    public String workflow() {
      var activities =
          Workflow.newLocalActivityStub(
              Activities.class,
              LocalActivityOptions.newBuilder()
                  .setStartToCloseTimeout(Duration.ofMinutes(1))
                  .build());
      return activities.echo();
    }

    @Override
    public void checkResult(Runner runner, Run run) throws Exception {
      assertEquals("echo", runner.waitForRunResult(run, String.class));
      var events = runner.getWorkflowHistory(run).getEventsList();
      var firstCompleted =
          events.stream()
              .filter(HistoryEvent::hasWorkflowTaskCompletedEventAttributes)
              .findFirst()
              .orElseThrow(
                  () -> new AssertionError("no completed workflow task recorded in history"));
      var marker =
          events.stream()
              .map(HistoryEvent::getMarkerRecordedEventAttributes)
              .filter(attributes -> attributes.getMarkerName().equals("LocalActivity"))
              .findFirst()
              .orElseThrow(
                  () -> new AssertionError("no local activity marker recorded in history"));
      assertEquals(
          firstCompleted.getEventId(),
          marker.getWorkflowTaskCompletedEventId(),
          "local activity marker was not recorded by the first completed workflow task");
    }
  }

  class EchoActivity implements Activities {
    @Override
    public String echo() {
      return "echo";
    }
  }
}
