package workflow_cancellation.reason;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertThrows;

import io.temporal.client.WorkflowFailedException;
import io.temporal.failure.CanceledFailure;
import io.temporal.sdkfeatures.Feature;
import io.temporal.sdkfeatures.Run;
import io.temporal.sdkfeatures.Runner;
import io.temporal.workflow.CancellationScope;
import io.temporal.workflow.QueryMethod;
import io.temporal.workflow.Workflow;
import io.temporal.workflow.WorkflowInterface;
import io.temporal.workflow.WorkflowMethod;

@WorkflowInterface
public interface feature extends Feature {
  @WorkflowMethod
  void workflow();

  @QueryMethod
  String cancellationReason();

  class Impl implements feature {
    private static final String CANCEL_REASON = "cancelled by the client";
    private String cancellationReason;

    @Override
    public void workflow() {
      try {
        Workflow.await(() -> CancellationScope.current().isCancelRequested());
      } finally {
        cancellationReason = CancellationScope.current().getCancellationReason();
      }
    }

    @Override
    public String cancellationReason() {
      return cancellationReason;
    }

    @Override
    public Run execute(Runner runner) throws Exception {
      var run = runner.executeSingleParameterlessWorkflow();
      runner.client.newUntypedWorkflowStub(run.execution.getWorkflowId()).cancel(CANCEL_REASON);
      return run;
    }

    @Override
    public void checkResult(Runner runner, Run run) throws Exception {
      var failure =
          assertThrows(
              WorkflowFailedException.class, () -> runner.waitForRunResult(run, Void.class));
      assertInstanceOf(CanceledFailure.class, failure.getCause());
      var stub = runner.client.newWorkflowStub(feature.class, run.execution.getWorkflowId());
      assertEquals(CANCEL_REASON, stub.cancellationReason());
    }
  }
}
