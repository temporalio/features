package search_attributes.upsert;

import io.temporal.api.history.v1.HistoryEvent;
import io.temporal.client.WorkflowOptions;
import io.temporal.common.converter.DefaultDataConverter;
import io.temporal.sdkfeatures.Feature;
import io.temporal.sdkfeatures.Run;
import io.temporal.sdkfeatures.Runner;
import io.temporal.workflow.SignalMethod;
import io.temporal.workflow.UpdateMethod;
import io.temporal.workflow.Workflow;
import io.temporal.workflow.WorkflowInterface;
import io.temporal.workflow.WorkflowMethod;
import java.util.stream.Collectors;
import org.junit.jupiter.api.Assertions;
import search_attributes.SearchAttributeChecks;

@WorkflowInterface
public interface feature extends Feature {
  @WorkflowMethod(name = "UpsertTypedSearchAttributes")
  void run();

  @UpdateMethod
  void change(boolean unset);

  @SignalMethod
  void finish();

  class Impl implements feature {
    private boolean finished;

    @Override
    public void run() {
      SearchAttributeChecks.checkInitialWorkflowValues();
      // Keep the run open so the close record cannot mask an unindexed unset.
      Workflow.await(() -> finished);
    }

    @Override
    public void change(boolean unset) {
      if (unset) {
        // 2. Unset
        Workflow.upsertTypedSearchAttributes(
            SearchAttributeChecks.KEYWORD.valueUnset(), SearchAttributeChecks.NUMBER.valueUnset());
        SearchAttributeChecks.checkWorkflowValues(null, null);
      } else {
        // 1. Overwrite
        Workflow.upsertTypedSearchAttributes(SearchAttributeChecks.KEYWORD.valueSet("new"));
        SearchAttributeChecks.checkWorkflowValues("new", 1L);
      }
    }

    @Override
    public void finish() {
      finished = true;
    }

    @Override
    public void workflowOptions(WorkflowOptions.Builder builder) {
      SearchAttributeChecks.startOptions(builder);
    }

    @Override
    public void checkResult(Runner runner, Run run) throws Exception {
      var stub = runner.client.newWorkflowStub(feature.class, run.execution.getWorkflowId());
      SearchAttributeChecks.checkStage(runner, run.execution, "old", 1L);
      // 1. Overwrite
      stub.change(false);
      SearchAttributeChecks.checkStage(runner, run.execution, "new", 1L);
      // 2. Unset while running
      stub.change(true);
      SearchAttributeChecks.checkStage(runner, run.execution, null, null);
      // Signal only after Visibility shows both keys unset on the running execution.
      stub.finish();
      runner.waitForRunResult(run);
      // 3. History
      var events =
          runner
              .client
              .fetchHistory(run.execution.getWorkflowId(), run.execution.getRunId())
              .getEvents();
      SearchAttributeChecks.checkStarted(events);
      var updates =
          events.stream()
              .filter(HistoryEvent::hasUpsertWorkflowSearchAttributesEventAttributes)
              .map(
                  event ->
                      event
                          .getUpsertWorkflowSearchAttributesEventAttributes()
                          .getSearchAttributes())
              .collect(Collectors.toList());
      Assertions.assertEquals(2, updates.size());
      var overwrite = updates.get(0);
      Assertions.assertFalse(
          overwrite.containsIndexedFields(SearchAttributeChecks.NUMBER.getName()));
      Assertions.assertEquals(
          "new",
          DefaultDataConverter.STANDARD_INSTANCE.fromPayload(
              overwrite.getIndexedFieldsOrThrow(SearchAttributeChecks.KEYWORD.getName()),
              String.class,
              String.class));
      SearchAttributeChecks.checkHistoryValues(updates.get(1), null, null);
    }
  }
}
