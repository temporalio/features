package schedule.overlap_buffer_one;

import io.temporal.api.common.v1.WorkflowExecution;
import io.temporal.api.enums.v1.ScheduleOverlapPolicy;
import io.temporal.api.schedule.v1.ScheduleInfo;
import io.temporal.api.workflowservice.v1.DescribeScheduleRequest;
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
import org.junit.jupiter.api.Assertions;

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

      // 1. Create a paused BUFFER_ONE schedule with a blocking workflow.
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
                          .setOverlap(ScheduleOverlapPolicy.SCHEDULE_OVERLAP_POLICY_BUFFER_ONE)
                          .build())
                  .setState(ScheduleState.newBuilder().setPaused(true).build())
                  .build(),
              ScheduleOptions.newBuilder().build());

      try {
        // 2. Trigger once and verify one action is running.
        handle.trigger();
        waitFor(runner, handle, 1, 1, 0, 0);

        // 3. Trigger twice more while the first action is running.
        //    Verify one is buffered and one is skipped due to overlap.
        handle.trigger();
        waitFor(runner, handle, 1, 1, 1, 0);

        handle.trigger();
        var first = waitFor(runner, handle, 1, 1, 1, 1).getRunningWorkflows(0);

        // 4. Unblock the first workflow, verify the buffered action starts a new run, then unblock
        // it.
        //    Verify two actions were taken, none are buffered, and one was skipped due to overlap.
        unblock(runner, first);

        var second = waitFor(runner, handle, 1, 2, 0, 1).getRunningWorkflows(0);
        Assertions.assertNotEquals(first.getRunId(), second.getRunId());

        unblock(runner, second);

        waitFor(runner, handle, 0, 2, 0, 1);
        return null;
      } finally {
        handle.delete();
      }
    }

    private static void unblock(Runner runner, WorkflowExecution execution) throws Exception {
      var workflowHandle = runner.client.newUntypedWorkflowStub(execution, Optional.empty());
      workflowHandle.signal("unblock");
      workflowHandle.getResult(10, TimeUnit.SECONDS, Void.class);
    }

    private static ScheduleInfo waitFor(
        Runner runner,
        ScheduleHandle handle,
        int running,
        long actions,
        long buffered,
        long skipped) {
      var request =
          DescribeScheduleRequest.newBuilder()
              .setNamespace(runner.config.namespace)
              .setScheduleId(handle.getId())
              .build();
      ScheduleInfo[] matched = new ScheduleInfo[1];
      runner.retry(
          () -> {
            ScheduleInfo info = runner.service.blockingStub().describeSchedule(request).getInfo();
            if (info.getRunningWorkflowsCount() == running
                && info.getActionCount() == actions
                && info.getBufferSize() == buffered
                && info.getOverlapSkipped() == skipped) {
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
