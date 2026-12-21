package side_effect.callback_failure_caught;

import io.temporal.sdkfeatures.Feature;
import io.temporal.sdkfeatures.Run;
import io.temporal.sdkfeatures.Runner;
import io.temporal.workflow.Workflow;
import io.temporal.workflow.WorkflowInterface;
import io.temporal.workflow.WorkflowMethod;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import org.junit.jupiter.api.Assertions;

@WorkflowInterface
public interface feature extends Feature {

  @WorkflowMethod
  String workflow();

  class Impl implements feature {
    private static final Map<String, Boolean> calledWorkflowIds = new ConcurrentHashMap<>();

    @Override
    public String workflow() {
      String workflowId = Workflow.getInfo().getWorkflowId();
      try {
        return Workflow.sideEffect(
            String.class,
            () -> {
              if (calledWorkflowIds.putIfAbsent(workflowId, true) == null) {
                throw new RuntimeException("first call failed");
              }
              return "second call";
            });
      } catch (Throwable e) {
        return "caught";
      }
    }

    @Override
    public void checkResult(Runner runner, Run run) {
      Assertions.assertEquals("second call", runner.waitForRunResult(run, String.class));
    }
  }
}
