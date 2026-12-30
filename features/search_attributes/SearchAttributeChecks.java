package search_attributes;

import io.temporal.api.common.v1.WorkflowExecution;
import io.temporal.api.history.v1.HistoryEvent;
import io.temporal.api.workflowservice.v1.ListWorkflowExecutionsRequest;
import io.temporal.client.WorkflowOptions;
import io.temporal.common.SearchAttributeKey;
import io.temporal.common.SearchAttributes;
import io.temporal.common.converter.DefaultDataConverter;
import io.temporal.failure.ApplicationFailure;
import io.temporal.sdkfeatures.Runner;
import io.temporal.workflow.Workflow;
import java.util.List;
import java.util.Objects;
import java.util.Optional;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Assertions;

public final class SearchAttributeChecks {
  public static final SearchAttributeKey<String> KEYWORD =
      SearchAttributeKey.forKeyword("FeaturesKeyword");
  public static final SearchAttributeKey<Long> NUMBER = SearchAttributeKey.forLong("FeaturesInt");

  private SearchAttributeChecks() {}

  public static void startOptions(WorkflowOptions.Builder builder) {
    builder.setTypedSearchAttributes(
        SearchAttributes.newBuilder().set(KEYWORD, "old").set(NUMBER, 1L).build());
  }

  public static void checkInitialWorkflowValues() {
    checkWorkflowValues("old", 1L);
  }

  public static void checkWorkflowValues(String keyword, Long number) {
    var attrs = Workflow.getTypedSearchAttributes();
    if (!Objects.equals(keyword, attrs.get(KEYWORD))
        || !Objects.equals(number, attrs.get(NUMBER))) {
      throw ApplicationFailure.newNonRetryableFailure(
          "Unexpected typed workflow search attributes", "SearchAttributes");
    }
  }

  public static void checkStage(Runner runner, WorkflowExecution run, String keyword, Long number)
      throws InterruptedException {
    var stub = runner.client.newUntypedWorkflowStub(run, Optional.empty());
    var attrs = stub.describe().getTypedSearchAttributes();
    Assertions.assertEquals(keyword, attrs.get(KEYWORD));
    Assertions.assertEquals(number, attrs.get(NUMBER));

    String predicate =
        keyword == null
            ? "FeaturesKeyword IS NULL AND FeaturesInt IS NULL AND ExecutionStatus = 'Running'"
            : String.format("FeaturesKeyword = '%s' AND FeaturesInt = %d", keyword, number);
    String query = String.format("WorkflowId = '%s' AND %s", run.getWorkflowId(), predicate);
    var request =
        ListWorkflowExecutionsRequest.newBuilder()
            .setNamespace(runner.config.namespace)
            .setQuery(query)
            .build();
    long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(10);
    while (System.nanoTime() < deadline) {
      var response =
          runner
              .service
              .blockingStub()
              .withDeadlineAfter(deadline - System.nanoTime(), TimeUnit.NANOSECONDS)
              .listWorkflowExecutions(request);
      if (response.getExecutionsList().stream().anyMatch(info -> info.getExecution().equals(run))) {
        return;
      }
      Thread.sleep(100);
    }
    Assertions.fail("Visibility did not find the run: " + query);
  }

  public static void checkStarted(List<HistoryEvent> events) {
    checkHistoryValues(
        events.get(0).getWorkflowExecutionStartedEventAttributes().getSearchAttributes(),
        "old",
        1L);
  }

  public static void checkHistoryValues(
      io.temporal.api.common.v1.SearchAttributes attrs, String keyword, Long number) {
    var converter = DefaultDataConverter.STANDARD_INSTANCE;
    Assertions.assertEquals(
        keyword,
        converter.fromPayload(
            attrs.getIndexedFieldsOrThrow(KEYWORD.getName()), String.class, String.class));
    Assertions.assertEquals(
        number,
        converter.fromPayload(
            attrs.getIndexedFieldsOrThrow(NUMBER.getName()), Long.class, Long.class));
  }
}
