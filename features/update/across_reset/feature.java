package update.across_reset;

import io.temporal.api.enums.v1.*;
import io.temporal.api.history.v1.HistoryEvent;
import io.temporal.api.workflowservice.v1.ResetWorkflowExecutionRequest;
import io.temporal.client.*;
import io.temporal.failure.ApplicationFailure;
import io.temporal.sdkfeatures.Feature;
import io.temporal.sdkfeatures.Run;
import io.temporal.sdkfeatures.Runner;
import io.temporal.workflow.*;
import java.util.Optional;
import java.util.UUID;
import java.util.concurrent.TimeUnit;
import java.util.function.Predicate;
import org.junit.jupiter.api.Assertions;

@WorkflowInterface
public interface feature extends Feature {
  @WorkflowMethod
  int workflow();

  @UpdateMethod
  int add(int delta, boolean blocked);

  @UpdateValidatorMethod(updateName = "add")
  void validate(int delta, boolean blocked);

  @SignalMethod
  void enable();

  @QueryMethod
  boolean enabled();

  @SignalMethod
  void release();

  @SignalMethod
  void finish();

  class Impl implements feature {
    private static final String UPDATE = "test-update";
    private static final String REJECTED = "rejected-on-original";
    private static final String FOLLOW_UP = "follow-up";

    private int count;
    private boolean enabled;
    private boolean released;
    private boolean finished;

    public int workflow() {
      Workflow.await(() -> finished);
      return count;
    }

    public int add(int delta, boolean blocked) {
      if (blocked) {
        Workflow.await(() -> released);
      }
      return count += delta;
    }

    public void validate(int delta, boolean blocked) {
      if (delta == 0 || (delta < 0 && !enabled)) {
        throw ApplicationFailure.newNonRetryableFailure("invalid delta", "InvalidDelta");
      }
    }

    public void enable() {
      enabled = true;
    }

    public boolean enabled() {
      return enabled;
    }

    public void release() {
      released = true;
    }

    public void finish() {
      finished = true;
    }

    @Override
    public Run execute(Runner runner) throws Exception {
      Run resetRun = null;
      // 1. Reapplied and accepted (delta 2)
      // 2. Reapplied and rejected (delta -2)
      // 3. Reset before Update completion (delta 3)
      for (int delta : new int[] {2, -2, 3}) {
        boolean reject = delta < 0;
        boolean blocked = delta == 3;
        Run original = runner.executeSingleParameterlessWorkflow();
        String workflowId = original.execution.getWorkflowId();
        String originalId = original.execution.getRunId();
        WorkflowStub stub =
            runner.client.newUntypedWorkflowStub(original.execution, Optional.empty());
        long boundary =
            waitForEvent(runner, original, HistoryEvent::hasWorkflowTaskCompletedEventAttributes);
        // 2. Enable Update A on the original run.
        if (reject) {
          stub.signal("enable");
          long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(10);
          while (!stub.query("enabled", Boolean.class)) {
            Assertions.assertTrue(System.nanoTime() < deadline, "Enable signal was not processed");
            Thread.sleep(100);
          }
        }
        // 3. Start the blocked Update and leave it incomplete.
        var update = stub.startUpdate(updateOptions(UPDATE, blocked), delta, blocked);
        if (!blocked) {
          Assertions.assertEquals(delta, update.getResult(10, TimeUnit.SECONDS));
        }
        // 2. Verify that the original run rejects Update B.
        if (reject) {
          var error =
              Assertions.assertThrows(
                  WorkflowUpdateException.class,
                  () -> stub.startUpdate(updateOptions(REJECTED, false), 0, false).getResult());
          Assertions.assertEquals(
              "InvalidDelta",
              Assertions.assertInstanceOf(ApplicationFailure.class, error.getCause()).getType());
        }
        checkHistory(runner, original, null, 0, !blocked, false, false);

        var request =
            ResetWorkflowExecutionRequest.newBuilder()
                .setNamespace(runner.config.namespace)
                .setWorkflowExecution(original.execution)
                .setReason("verify Update reapplication")
                .setRequestId(UUID.randomUUID().toString())
                .setWorkflowTaskFinishEventId(boundary);
        // 2. Exclude the enable signal so the reset run rejects Update A.
        if (reject) {
          request.addResetReapplyExcludeTypes(
              ResetReapplyExcludeType.RESET_REAPPLY_EXCLUDE_TYPE_SIGNAL);
        }
        var resetId =
            runner.service.blockingStub().resetWorkflowExecution(request.build()).getRunId();
        Assertions.assertFalse(resetId.isEmpty());
        Assertions.assertNotEquals(originalId, resetId);
        resetRun =
            new Run(original.method, original.execution.toBuilder().setRunId(resetId).build());
        var resetStub = runner.client.newUntypedWorkflowStub(resetRun.execution, Optional.empty());
        boolean followUp = !reject && !blocked;
        int expected = reject ? 0 : delta;
        if (!reject) {
          waitForEvent(
              runner,
              resetRun,
              e ->
                  UPDATE.equals(
                      e.getWorkflowExecutionUpdateAcceptedEventAttributes()
                          .getProtocolInstanceId()));
          // 3. Verify the Update is still pending before releasing it on the reset run.
          if (blocked) {
            checkHistory(runner, resetRun, originalId, boundary, false, false, false);
            resetStub.signal("release");
          }
          Assertions.assertEquals(
              delta,
              resetStub.getUpdateHandle(UPDATE, Integer.class).getResult(10, TimeUnit.SECONDS));
        }
        // 1. Send a fresh Update after the reapplied Update completes.
        if (followUp) {
          expected += 5;
          Assertions.assertEquals(
              expected,
              resetStub
                  .startUpdate(updateOptions(FOLLOW_UP, false), 5, false)
                  .getResult(10, TimeUnit.SECONDS));
        }
        resetStub.signal("finish");
        Assertions.assertEquals(expected, resetStub.getResult(10, TimeUnit.SECONDS, Integer.class));
        checkHistory(runner, resetRun, originalId, boundary, !reject, reject, followUp);
      }
      return resetRun;
    }

    private static UpdateOptions<Integer> updateOptions(String id, boolean blocked) {
      return UpdateOptions.newBuilder(Integer.class)
          .setUpdateName("add")
          .setUpdateId(id)
          .setWaitForStage(blocked ? WorkflowUpdateStage.ACCEPTED : WorkflowUpdateStage.COMPLETED)
          .build();
    }

    private static long waitForEvent(Runner runner, Run run, Predicate<HistoryEvent> predicate)
        throws InterruptedException {
      long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(10);
      do {
        for (var event :
            runner
                .client
                .fetchHistory(run.execution.getWorkflowId(), run.execution.getRunId())
                .getEvents()) {
          if (predicate.test(event)) {
            return event.getEventId();
          }
        }
        Thread.sleep(100);
      } while (System.nanoTime() < deadline);
      throw new AssertionError("Expected history event was not recorded");
    }

    private static void checkHistory(
        Runner runner,
        Run run,
        String originalId,
        long boundary,
        boolean completed,
        boolean rejected,
        boolean followUp) {
      long reset = 0;
      long admitted = 0;
      long accepted = 0;
      long completion = 0;
      long followUpAccepted = 0;
      long followUpCompleted = 0;
      for (var event :
          runner
              .client
              .fetchHistory(run.execution.getWorkflowId(), run.execution.getRunId())
              .getEvents()) {
        long id = event.getEventId();
        if (id == boundary) {
          var failure = event.getWorkflowTaskFailedEventAttributes();
          Assertions.assertEquals(
              WorkflowTaskFailedCause.WORKFLOW_TASK_FAILED_CAUSE_RESET_WORKFLOW,
              failure.getCause());
          Assertions.assertEquals(originalId, failure.getBaseRunId());
          Assertions.assertEquals(run.execution.getRunId(), failure.getNewRunId());
          reset = id;
        }
        switch (event.getEventType()) {
          case EVENT_TYPE_WORKFLOW_EXECUTION_UPDATE_ADMITTED:
            var admission = event.getWorkflowExecutionUpdateAdmittedEventAttributes();
            Assertions.assertEquals(UPDATE, admission.getRequest().getMeta().getUpdateId());
            Assertions.assertEquals(
                UpdateAdmittedEventOrigin.UPDATE_ADMITTED_EVENT_ORIGIN_REAPPLY,
                admission.getOrigin());
            Assertions.assertEquals(0, admitted);
            admitted = id;
            break;
          case EVENT_TYPE_WORKFLOW_EXECUTION_UPDATE_ACCEPTED:
            var updateId =
                event.getWorkflowExecutionUpdateAcceptedEventAttributes().getProtocolInstanceId();
            if (FOLLOW_UP.equals(updateId)) {
              Assertions.assertTrue(followUp);
              Assertions.assertEquals(0, followUpAccepted);
              followUpAccepted = id;
              break;
            }
            Assertions.assertEquals(UPDATE, updateId);
            Assertions.assertEquals(0, accepted);
            accepted = id;
            break;
          case EVENT_TYPE_WORKFLOW_EXECUTION_UPDATE_COMPLETED:
            long acceptedId =
                event.getWorkflowExecutionUpdateCompletedEventAttributes().getAcceptedEventId();
            if (followUpAccepted != 0 && acceptedId == followUpAccepted) {
              Assertions.assertEquals(0, followUpCompleted);
              followUpCompleted = id;
              break;
            }
            Assertions.assertEquals(accepted, acceptedId);
            Assertions.assertEquals(0, completion);
            completion = id;
            break;
          case EVENT_TYPE_WORKFLOW_EXECUTION_UPDATE_REJECTED:
            Assertions.fail("Unexpected Update rejection event");
            break;
          default:
            break;
        }
      }
      Assertions.assertEquals(boundary, reset);
      Assertions.assertTrue(
          boundary == 0 ? admitted == 0 : admitted > reset, "Unexpected admission history");
      Assertions.assertTrue(
          rejected ? accepted == 0 : accepted > admitted, "Unexpected acceptance history");
      Assertions.assertTrue(
          completed ? completion > accepted : completion == 0, "Unexpected completion history");
      if (followUp) {
        Assertions.assertTrue(
            followUpAccepted > completion && followUpCompleted > followUpAccepted);
      }
    }
  }
}
