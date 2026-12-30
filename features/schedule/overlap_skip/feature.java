package schedule.overlap_skip;

import io.temporal.api.common.v1.WorkflowExecution;
import io.temporal.api.enums.v1.ScheduleOverlapPolicy;
import io.temporal.client.WorkflowOptions;
import io.temporal.client.schedules.*;
import io.temporal.sdkfeatures.Feature;
import io.temporal.sdkfeatures.Run;
import io.temporal.sdkfeatures.Runner;
import io.temporal.workflow.SignalMethod;
import io.temporal.workflow.Workflow;
import io.temporal.workflow.WorkflowInterface;
import io.temporal.workflow.WorkflowMethod;
import java.time.Duration;
import java.util.List;
import java.util.Optional;
import java.util.UUID;
import java.util.concurrent.TimeUnit;

@WorkflowInterface
public interface feature extends Feature {

  @WorkflowMethod
  void workflow();

  @SignalMethod
  void unblock();

  class Impl implements feature {
    private boolean unblocked;

    @Override
    public void workflow() {
      Workflow.await(() -> unblocked);
    }

    @Override
    public void unblock() {
      unblocked = true;
    }

    @Override
    public Run execute(Runner runner) throws Exception {
      ScheduleClient client =
          ScheduleClient.newInstance(
              runner.service,
              ScheduleClientOptions.newBuilder().setNamespace(runner.config.namespace).build());

      // 1. Create a paused SKIP schedule with a blocking workflow.
      ScheduleHandle handle =
          client.createSchedule(
              UUID.randomUUID().toString(),
              Schedule.newBuilder()
                  .setAction(
                      ScheduleActionStartWorkflow.newBuilder()
                          .setWorkflowType(feature.class)
                          .setOptions(
                              WorkflowOptions.newBuilder()
                                  .setWorkflowId(UUID.randomUUID().toString())
                                  .setTaskQueue(runner.config.taskQueue)
                                  .build())
                          .build())
                  .setSpec(
                      ScheduleSpec.newBuilder()
                          .setIntervals(List.of(new ScheduleIntervalSpec(Duration.ofHours(1))))
                          .build())
                  .setPolicy(
                      SchedulePolicy.newBuilder()
                          .setOverlap(ScheduleOverlapPolicy.SCHEDULE_OVERLAP_POLICY_SKIP)
                          .build())
                  .setState(ScheduleState.newBuilder().setPaused(true).build())
                  .build(),
              ScheduleOptions.newBuilder().build());

      try {
        // 2. Trigger once and verify one action is running.
        handle.trigger();
        waitFor(runner, handle, 1, 0);

        // 3. Trigger again while the first action is running and verify the trigger is skipped due
        // to overlap.
        handle.trigger();
        ScheduleActionExecutionStartWorkflow execution =
            (ScheduleActionExecutionStartWorkflow)
                waitFor(runner, handle, 1, 1).getRunningActions().get(0);

        // 4. Unblock the workflow and verify one action was taken and one was skipped due to
        // overlap.
        var workflowHandle =
            runner.client.newUntypedWorkflowStub(
                WorkflowExecution.newBuilder()
                    .setWorkflowId(execution.getWorkflowId())
                    .setRunId(execution.getFirstExecutionRunId())
                    .build(),
                Optional.empty());
        workflowHandle.signal("unblock");
        workflowHandle.getResult(10, TimeUnit.SECONDS, Void.class);

        waitFor(runner, handle, 0, 1);
        return null;
      } finally {
        handle.delete();
      }
    }

    private static ScheduleInfo waitFor(
        Runner runner, ScheduleHandle handle, int running, int skipped) {
      ScheduleInfo[] matched = new ScheduleInfo[1];
      runner.retry(
          () -> {
            ScheduleInfo info = handle.describe().getInfo();
            if (info.getRunningActions().size() == running
                && info.getNumActions() == 1
                && info.getNumActionsSkippedOverlap() == skipped) {
              matched[0] = info;
              return true;
            }
            return false;
          },
          100,
          Duration.ofMillis(100));
      return matched[0];
    }
  }
}
