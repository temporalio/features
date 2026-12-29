package update_with_start.basic;

import io.grpc.Status;
import io.grpc.StatusRuntimeException;
import io.temporal.api.common.v1.WorkflowExecution;
import io.temporal.api.enums.v1.WorkflowIdConflictPolicy;
import io.temporal.client.UpdateOptions;
import io.temporal.client.WithStartWorkflowOperation;
import io.temporal.client.WorkflowClient;
import io.temporal.client.WorkflowException;
import io.temporal.client.WorkflowExecutionAlreadyStarted;
import io.temporal.client.WorkflowOptions;
import io.temporal.client.WorkflowServiceException;
import io.temporal.client.WorkflowUpdateException;
import io.temporal.client.WorkflowUpdateStage;
import io.temporal.common.metadata.POJOWorkflowImplMetadata;
import io.temporal.failure.ApplicationFailure;
import io.temporal.sdkfeatures.Feature;
import io.temporal.sdkfeatures.Run;
import io.temporal.sdkfeatures.Runner;
import io.temporal.sdkfeatures.SimpleWorkflow;
import io.temporal.worker.Worker;
import io.temporal.workflow.SignalMethod;
import io.temporal.workflow.UpdateMethod;
import io.temporal.workflow.UpdateValidatorMethod;
import io.temporal.workflow.Workflow;
import io.temporal.workflow.WorkflowInit;
import io.temporal.workflow.WorkflowInterface;
import io.temporal.workflow.WorkflowMethod;
import java.time.Duration;
import java.util.UUID;
import org.junit.jupiter.api.Assertions;

public interface feature extends Feature, SimpleWorkflow {

  @WorkflowInterface
  interface MyWorkflow {
    @WorkflowMethod
    String run(String initial);

    @UpdateMethod
    String add(int delta);

    @UpdateValidatorMethod(updateName = "add")
    void validateAdd(int delta);

    @SignalMethod
    void finish();
  }

  class MyWorkflowImpl implements MyWorkflow {
    private final String state;
    private int counter = 0;
    private boolean finished = false;

    @WorkflowInit
    public MyWorkflowImpl(String initial) {
      this.state = initial;
    }

    @Override
    public String run(String initial) {
      Workflow.await(() -> this.finished);
      return state + ":" + counter;
    }

    @Override
    public String add(int delta) {
      counter += delta;
      return state + ":" + counter;
    }

    @Override
    public void validateAdd(int delta) {
      if (delta < 0) {
        throw ApplicationFailure.newFailure("delta must be non-negative: " + delta, "InvalidDelta");
      }
    }

    @Override
    public void finish() {
      this.finished = true;
    }
  }

  class Impl implements feature {
    @Override
    public void workflow() {}

    @Override
    public void prepareWorker(Worker worker) {
      worker.registerWorkflowImplementationTypes(MyWorkflowImpl.class);
    }

    @Override
    public Run execute(Runner runner) throws Exception {
      runner.skipIfUpdateNotSupported();

      var wfId = "update-with-start-" + UUID.randomUUID();

      // 1. New run
      var stub1 =
          runner.client.newWorkflowStub(
              MyWorkflow.class,
              WorkflowOptions.newBuilder()
                  .setWorkflowId(wfId)
                  .setTaskQueue(runner.config.taskQueue)
                  .setWorkflowExecutionTimeout(Duration.ofMinutes(1))
                  .setWorkflowIdConflictPolicy(
                      WorkflowIdConflictPolicy.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING)
                  .build());
      var startOp1 = new WithStartWorkflowOperation<>(stub1::run, "start-1");
      var updateHandle1 =
          WorkflowClient.startUpdateWithStart(
              stub1::add,
              1,
              UpdateOptions.newBuilder(String.class)
                  .setWaitForStage(WorkflowUpdateStage.COMPLETED)
                  .build(),
              startOp1);
      Assertions.assertEquals("start-1:1", updateHandle1.getResultAsync().get());
      WorkflowExecution exec1 = updateHandle1.getExecution();
      Assertions.assertEquals(wfId, exec1.getWorkflowId());
      Assertions.assertFalse(exec1.getRunId().isEmpty());

      // 2. USE_EXISTING attaches to existing run without applying replacement start input
      var stub2 =
          runner.client.newWorkflowStub(
              MyWorkflow.class,
              WorkflowOptions.newBuilder()
                  .setWorkflowId(wfId)
                  .setTaskQueue(runner.config.taskQueue)
                  .setWorkflowExecutionTimeout(Duration.ofMinutes(1))
                  .setWorkflowIdConflictPolicy(
                      WorkflowIdConflictPolicy.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING)
                  .build());
      var startOp2 = new WithStartWorkflowOperation<>(stub2::run, "start-replacement");
      var updateHandle2 =
          WorkflowClient.startUpdateWithStart(
              stub2::add,
              2,
              UpdateOptions.newBuilder(String.class)
                  .setWaitForStage(WorkflowUpdateStage.COMPLETED)
                  .build(),
              startOp2);
      Assertions.assertEquals("start-1:3", updateHandle2.getResultAsync().get());
      Assertions.assertEquals(exec1.getRunId(), updateHandle2.getExecution().getRunId());

      // 3. FAIL fails on already-running workflow and leaves it untouched
      var stubFail =
          runner.client.newWorkflowStub(
              MyWorkflow.class,
              WorkflowOptions.newBuilder()
                  .setWorkflowId(wfId)
                  .setTaskQueue(runner.config.taskQueue)
                  .setWorkflowExecutionTimeout(Duration.ofMinutes(1))
                  .setWorkflowIdConflictPolicy(
                      WorkflowIdConflictPolicy.WORKFLOW_ID_CONFLICT_POLICY_FAIL)
                  .build());
      var startOpFail = new WithStartWorkflowOperation<>(stubFail::run, "start-fail");
      WorkflowException failEx =
          Assertions.assertThrows(
              WorkflowException.class,
              () ->
                  WorkflowClient.executeUpdateWithStart(
                      stubFail::add,
                      10,
                      UpdateOptions.newBuilder(String.class).build(),
                      startOpFail));
      if (!(failEx instanceof WorkflowExecutionAlreadyStarted)) {
        Assertions.assertInstanceOf(WorkflowServiceException.class, failEx);
        Assertions.assertInstanceOf(StatusRuntimeException.class, failEx.getCause());
        Assertions.assertEquals(
            Status.Code.ALREADY_EXISTS,
            ((StatusRuntimeException) failEx.getCause()).getStatus().getCode());
      }

      // 4. Duplicate Update ID applies the state change only once
      var dedupeUpdateId = "update-with-start-dedupe";
      for (int i = 0; i < 2; i++) {
        var stubDedupe =
            runner.client.newWorkflowStub(
                MyWorkflow.class,
                WorkflowOptions.newBuilder()
                    .setWorkflowId(wfId)
                    .setTaskQueue(runner.config.taskQueue)
                    .setWorkflowExecutionTimeout(Duration.ofMinutes(1))
                    .setWorkflowIdConflictPolicy(
                        WorkflowIdConflictPolicy.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING)
                    .build());
        var startOpDedupe = new WithStartWorkflowOperation<>(stubDedupe::run, "start-dedupe");
        String resDedupe =
            WorkflowClient.executeUpdateWithStart(
                stubDedupe::add,
                5,
                UpdateOptions.newBuilder(String.class).setUpdateId(dedupeUpdateId).build(),
                startOpDedupe);
        Assertions.assertEquals("start-1:8", resDedupe);
      }

      // 5. Validator rejection returns an error and records no WorkflowExecutionUpdateAccepted
      var rejectWfId = "update-with-start-reject-" + UUID.randomUUID();
      var stubReject =
          runner.client.newWorkflowStub(
              MyWorkflow.class,
              WorkflowOptions.newBuilder()
                  .setWorkflowId(rejectWfId)
                  .setTaskQueue(runner.config.taskQueue)
                  .setWorkflowExecutionTimeout(Duration.ofMinutes(1))
                  .setWorkflowIdConflictPolicy(
                      WorkflowIdConflictPolicy.WORKFLOW_ID_CONFLICT_POLICY_FAIL)
                  .build());
      var startOpReject = new WithStartWorkflowOperation<>(stubReject::run, "start-reject");
      WorkflowUpdateException rejectEx =
          Assertions.assertThrows(
              WorkflowUpdateException.class,
              () ->
                  WorkflowClient.executeUpdateWithStart(
                      stubReject::add,
                      -1,
                      UpdateOptions.newBuilder(String.class).build(),
                      startOpReject));
      Assertions.assertInstanceOf(ApplicationFailure.class, rejectEx.getCause());
      Assertions.assertEquals("InvalidDelta", ((ApplicationFailure) rejectEx.getCause()).getType());

      var rejectExistingStub = runner.client.newWorkflowStub(MyWorkflow.class, rejectWfId);
      rejectExistingStub.finish();
      Assertions.assertEquals("start-reject:0", startOpReject.getResult());

      var wfMethod =
          POJOWorkflowImplMetadata.newInstance(MyWorkflowImpl.class).getWorkflowMethods().get(0);
      var rejectRun =
          new Run(wfMethod, WorkflowExecution.newBuilder().setWorkflowId(rejectWfId).build());
      var rejectHistory = runner.getWorkflowHistory(rejectRun);
      long acceptedCount =
          rejectHistory.getEventsList().stream()
              .filter(e -> e.hasWorkflowExecutionUpdateAcceptedEventAttributes())
              .count();
      long rejectedCount =
          rejectHistory.getEventsList().stream()
              .filter(e -> e.hasWorkflowExecutionUpdateRejectedEventAttributes())
              .count();
      Assertions.assertEquals(0, acceptedCount);
      Assertions.assertEquals(0, rejectedCount);

      // Finish wf-1
      var existingStub = runner.client.newWorkflowStub(MyWorkflow.class, wfId);
      existingStub.finish();
      var run1 = new Run(wfMethod, exec1);
      Assertions.assertEquals("start-1:8", runner.waitForRunResult(run1, String.class));

      var wf1History = runner.getWorkflowHistory(run1);
      long completedCount =
          wf1History.getEventsList().stream()
              .filter(e -> e.hasWorkflowExecutionUpdateCompletedEventAttributes())
              .count();
      Assertions.assertEquals(3, completedCount);
      runner.requireNoUpdateRejectedEvents(run1);

      return run1;
    }

    @Override
    public void checkResult(Runner runner, Run run) throws Exception {
      Assertions.assertEquals("start-1:8", runner.waitForRunResult(run, String.class));
    }
  }
}
