import io.temporal.client.WorkflowClient;
import io.temporal.serviceclient.WorkflowServiceStubs;
import io.temporal.worker.Worker;
import io.temporal.worker.WorkerFactory;
import io.temporal.worker.WorkerOptions;
import java.time.Duration;

class WorkerSnippet {
  public static void main(String[] args) {
    WorkflowServiceStubs service = WorkflowServiceStubs.newLocalServiceStubs();
    WorkflowClient client = WorkflowClient.newInstance(service);

    // @@@SNIPSTART java-worker-max-cached-workflows
    // Java has no zero-size Workflow cache: setWorkflowCacheSize(0) means the default.
    // Turning off sticky execution sends every Workflow Task with full history,
    // so the Workflow replays from the beginning each time.
    WorkerOptions options =
        WorkerOptions.newBuilder().setStickyQueueScheduleToStartTimeout(Duration.ZERO).build();
    WorkerFactory factory = WorkerFactory.newInstance(client);
    Worker worker = factory.newWorker("task-queue", options);
    // @@@SNIPEND

    factory.start();
  }
}
