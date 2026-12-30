package search_attributes.set;

import io.temporal.client.WorkflowOptions;
import io.temporal.sdkfeatures.Feature;
import io.temporal.sdkfeatures.Run;
import io.temporal.sdkfeatures.Runner;
import io.temporal.workflow.WorkflowInterface;
import io.temporal.workflow.WorkflowMethod;
import search_attributes.SearchAttributeChecks;

@WorkflowInterface
public interface feature extends Feature {
  @WorkflowMethod(name = "SetTypedSearchAttributes")
  void run();

  class Impl implements feature {
    @Override
    public void run() {
      // 1. Workflow info
      SearchAttributeChecks.checkInitialWorkflowValues();
    }

    @Override
    public void workflowOptions(WorkflowOptions.Builder builder) {
      SearchAttributeChecks.startOptions(builder);
    }

    @Override
    public void checkResult(Runner runner, Run run) throws Exception {
      runner.waitForRunResult(run);
      // 2. Describe; 3. Visibility
      SearchAttributeChecks.checkStage(runner, run.execution, "old", 1L);
      // 2. History
      SearchAttributeChecks.checkStarted(
          runner
              .client
              .fetchHistory(run.execution.getWorkflowId(), run.execution.getRunId())
              .getEvents());
    }
  }
}
