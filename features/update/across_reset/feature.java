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
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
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
      reappliedAndAccepted(runner);
      reappliedAndRejected(runner);
      return resetBeforeCompletion(runner);
    }

    private static void reappliedAndAccepted(Runner runner) throws Exception {
      var started = startRun(runner);
      var original = bind(runner, started.run());
      Assertions.assertEquals(2, updateResult(original, UPDATE, 2));

      // Reset to before the original Update, then wait for it without resending it.
      var reset = resetRun(runner, started);
      var stub = bind(runner, reset);
      waitForAcceptance(runner, reset);
      Assertions.assertEquals(2, reappliedResult(stub));
      Assertions.assertEquals(7, updateResult(stub, FOLLOW_UP, 5));
      Assertions.assertEquals(7, finishRun(stub));

      // History distinguishes the reapplied Update from the fresh one and proves their order.
      var updates = readUpdates(runner, reset);
      Assertions.assertEquals(Set.of(UPDATE, FOLLOW_UP), updates.keySet());
      var reapplied = updates.get(UPDATE);
      var fresh = updates.get(FOLLOW_UP);
      Assertions.assertTrue(started.boundary() < reapplied.admitted);
      Assertions.assertTrue(reapplied.admitted < reapplied.accepted);
      Assertions.assertTrue(reapplied.accepted < reapplied.completed);
      Assertions.assertEquals(0, fresh.admitted);
      Assertions.assertTrue(
          reapplied.completed < fresh.accepted && fresh.accepted < fresh.completed);
    }

    private static void reappliedAndRejected(Runner runner) throws Exception {
      // On the original run, the signal allows Update A to complete but does not allow Update B.
      var started = startRun(runner);
      var original = bind(runner, started.run());
      original.signal("enable");
      long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(30);
      while (!original.query("enabled", Boolean.class)) {
        Assertions.assertTrue(System.nanoTime() < deadline, "Enable signal was not processed");
        Thread.sleep(100);
      }
      Assertions.assertEquals(-2, updateResult(original, UPDATE, -2));
      var error =
          Assertions.assertThrows(
              WorkflowUpdateException.class, () -> updateResult(original, REJECTED, 0));
      Assertions.assertEquals(
          "InvalidDelta",
          Assertions.assertInstanceOf(ApplicationFailure.class, error.getCause()).getType());
      var originalUpdates = readUpdates(runner, started.run());
      Assertions.assertEquals(Set.of(UPDATE), originalUpdates.keySet());
      var updateA = originalUpdates.get(UPDATE);
      Assertions.assertEquals(0, updateA.admitted);
      Assertions.assertTrue(
          started.boundary() < updateA.accepted && updateA.accepted < updateA.completed);

      // Exclude the signal from reapplication so Update A is invalid on the reset run.
      var reset =
          resetRun(runner, started, ResetReapplyExcludeType.RESET_REAPPLY_EXCLUDE_TYPE_SIGNAL);
      Assertions.assertEquals(0, finishRun(bind(runner, reset)));

      // Check the closed run: A was readmitted but never accepted or completed, and B is absent.
      var updates = readUpdates(runner, reset);
      Assertions.assertEquals(Set.of(UPDATE), updates.keySet());
      var reapplied = updates.get(UPDATE);
      Assertions.assertTrue(started.boundary() < reapplied.admitted);
      Assertions.assertEquals(0, reapplied.accepted);
      Assertions.assertEquals(0, reapplied.completed);
    }

    private static Run resetBeforeCompletion(Runner runner) throws Exception {
      // Leave the Update accepted but incomplete on the original run.
      var started = startRun(runner);
      var original = bind(runner, started.run());
      original.startUpdate(updateOptions(UPDATE, WorkflowUpdateStage.ACCEPTED), 3, true);
      var originalUpdates = readUpdates(runner, started.run());
      Assertions.assertEquals(Set.of(UPDATE), originalUpdates.keySet());
      var inFlight = originalUpdates.get(UPDATE);
      Assertions.assertEquals(0, inFlight.admitted);
      Assertions.assertTrue(started.boundary() < inFlight.accepted);
      Assertions.assertEquals(0, inFlight.completed);

      // The same Update must still be incomplete after acceptance on the reset run.
      var reset = resetRun(runner, started);
      var stub = bind(runner, reset);
      waitForAcceptance(runner, reset);
      var reapplied = readUpdates(runner, reset).get(UPDATE);
      Assertions.assertNotNull(reapplied);
      Assertions.assertTrue(
          started.boundary() < reapplied.admitted && reapplied.admitted < reapplied.accepted);
      Assertions.assertEquals(0, reapplied.completed);

      // Release only the reset run and verify that the Update changes state once.
      stub.signal("release");
      Assertions.assertEquals(3, reappliedResult(stub));
      Assertions.assertEquals(3, finishRun(stub));
      var updates = readUpdates(runner, reset);
      Assertions.assertEquals(Set.of(UPDATE), updates.keySet());
      Assertions.assertTrue(reapplied.accepted < updates.get(UPDATE).completed);
      return reset;
    }

    private static class StartedRun {
      private final Run run;
      private final long boundary;

      StartedRun(Run run, long boundary) {
        this.run = run;
        this.boundary = boundary;
      }

      Run run() {
        return run;
      }

      long boundary() {
        return boundary;
      }
    }

    private static StartedRun startRun(Runner runner) throws Exception {
      var run = runner.executeSingleParameterlessWorkflow();
      var initial =
          waitForEvent(runner, run, HistoryEvent::hasWorkflowTaskCompletedEventAttributes);
      return new StartedRun(run, initial.getEventId());
    }

    private static Run resetRun(
        Runner runner, StartedRun started, ResetReapplyExcludeType... excludes)
        throws InterruptedException {
      var original = started.run();
      var request =
          ResetWorkflowExecutionRequest.newBuilder()
              .setNamespace(runner.config.namespace)
              .setWorkflowExecution(original.execution)
              .setReason("verify Update reapplication")
              .setRequestId(UUID.randomUUID().toString())
              .setWorkflowTaskFinishEventId(started.boundary())
              .addAllResetReapplyExcludeTypes(List.of(excludes));
      var resetId =
          runner.service.blockingStub().resetWorkflowExecution(request.build()).getRunId();
      Assertions.assertFalse(resetId.isEmpty());
      Assertions.assertNotEquals(original.execution.getRunId(), resetId);
      var reset =
          new Run(original.method, original.execution.toBuilder().setRunId(resetId).build());
      var marker = waitForEvent(runner, reset, e -> e.getEventId() == started.boundary());
      var failure = marker.getWorkflowTaskFailedEventAttributes();
      Assertions.assertEquals(
          WorkflowTaskFailedCause.WORKFLOW_TASK_FAILED_CAUSE_RESET_WORKFLOW, failure.getCause());
      Assertions.assertEquals(original.execution.getRunId(), failure.getBaseRunId());
      Assertions.assertEquals(resetId, failure.getNewRunId());
      return reset;
    }

    private static WorkflowStub bind(Runner runner, Run run) {
      return runner.client.newUntypedWorkflowStub(
          WorkflowTargetOptions.newBuilder()
              .setWorkflowId(run.execution.getWorkflowId())
              .setRunId(run.execution.getRunId())
              .build());
    }

    private static int finishRun(WorkflowStub stub) throws Exception {
      stub.signal("finish");
      return stub.getResult(30, TimeUnit.SECONDS, Integer.class);
    }

    private static int updateResult(WorkflowStub stub, String id, int delta) throws Exception {
      return stub.startUpdate(updateOptions(id, WorkflowUpdateStage.COMPLETED), delta, false)
          .getResult(30, TimeUnit.SECONDS);
    }

    private static int reappliedResult(WorkflowStub stub) throws Exception {
      return stub.getUpdateHandle(UPDATE, Integer.class).getResult(30, TimeUnit.SECONDS);
    }

    private static void waitForAcceptance(Runner runner, Run run) throws InterruptedException {
      waitForEvent(
          runner,
          run,
          e ->
              UPDATE.equals(
                  e.getWorkflowExecutionUpdateAcceptedEventAttributes().getProtocolInstanceId()));
    }

    private static UpdateOptions<Integer> updateOptions(String id, WorkflowUpdateStage stage) {
      return UpdateOptions.newBuilder(Integer.class)
          .setUpdateName("add")
          .setUpdateId(id)
          .setWaitForStage(stage)
          .build();
    }

    private static HistoryEvent waitForEvent(
        Runner runner, Run run, Predicate<HistoryEvent> predicate) throws InterruptedException {
      long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(30);
      do {
        for (var event :
            runner
                .client
                .fetchHistory(run.execution.getWorkflowId(), run.execution.getRunId())
                .getEvents()) {
          if (predicate.test(event)) {
            return event;
          }
        }
        Thread.sleep(100);
      } while (System.nanoTime() < deadline);
      throw new AssertionError("Expected history event was not recorded");
    }

    private static class UpdateEvents {
      long admitted;
      long accepted;
      long completed;
    }

    private static Map<String, UpdateEvents> readUpdates(Runner runner, Run run) {
      var updates = new HashMap<String, UpdateEvents>();
      var accepted = new HashMap<Long, UpdateEvents>();
      for (var event :
          runner
              .client
              .fetchHistory(run.execution.getWorkflowId(), run.execution.getRunId())
              .getEvents()) {
        long id = event.getEventId();
        if (event.hasWorkflowExecutionUpdateAdmittedEventAttributes()) {
          var admission = event.getWorkflowExecutionUpdateAdmittedEventAttributes();
          Assertions.assertEquals(
              UpdateAdmittedEventOrigin.UPDATE_ADMITTED_EVENT_ORIGIN_REAPPLY,
              admission.getOrigin());
          var events =
              updates.computeIfAbsent(
                  admission.getRequest().getMeta().getUpdateId(), key -> new UpdateEvents());
          Assertions.assertEquals(0, events.admitted);
          events.admitted = id;
        }
        if (event.hasWorkflowExecutionUpdateAcceptedEventAttributes()) {
          var acceptance = event.getWorkflowExecutionUpdateAcceptedEventAttributes();
          var events =
              updates.computeIfAbsent(
                  acceptance.getProtocolInstanceId(), key -> new UpdateEvents());
          Assertions.assertEquals(0, events.accepted);
          events.accepted = id;
          accepted.put(id, events);
        }
        if (event.hasWorkflowExecutionUpdateCompletedEventAttributes()) {
          var completion = event.getWorkflowExecutionUpdateCompletedEventAttributes();
          var events = accepted.get(completion.getAcceptedEventId());
          Assertions.assertNotNull(events);
          Assertions.assertEquals(0, events.completed);
          events.completed = id;
        }
        Assertions.assertFalse(event.hasWorkflowExecutionUpdateRejectedEventAttributes());
      }
      return updates;
    }
  }
}
