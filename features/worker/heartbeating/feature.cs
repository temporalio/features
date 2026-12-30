namespace worker.heartbeating;

using Temporalio.Api.WorkflowService.V1;
using Temporalio.Client;
using Temporalio.Features.Harness;
using Temporalio.Runtime;
using Temporalio.Worker;
using Temporalio.Workflows;
using Xunit;

class Feature : IFeature
{
    public void ConfigureClient(Runner runner, TemporalClientConnectOptions options) =>
        options.Runtime = new TemporalRuntime(new()
        {
            WorkerHeartbeatInterval = TimeSpan.FromSeconds(1),
        });

    public void ConfigureWorker(Runner runner, TemporalWorkerOptions options) =>
        options.AddWorkflow<NoopWorkflow>();

    public async Task<WorkflowHandle?> ExecuteAsync(Runner runner)
    {
        var service = runner.Client.WorkflowService;
        var ns = runner.Client.Options.Namespace;
        var queue = runner.WorkerOptions.TaskQueue;
#pragma warning disable CS0612, CS0618
        var list = new ListWorkersRequest { Namespace = ns, Query = $"TaskQueue=\"{queue}\"" };
        using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(30));
        var rpcOptions = new RpcOptions { CancellationToken = deadline.Token };
        string? instanceKey = null;
        DateTime? firstHeartbeat = null;
        while (true)
        {
            // 1. List workers
            if (instanceKey is null)
            {
                var response = await service.ListWorkersAsync(list, rpcOptions);
                var listed = response.WorkersInfo.FirstOrDefault(info => info.WorkerHeartbeat?.TaskQueue == queue);
                if (listed is not null)
                {
                    instanceKey = listed.WorkerHeartbeat.WorkerInstanceKey;
                    Assert.False(string.IsNullOrEmpty(instanceKey), "Listed worker has no instance key");
                }
            }
            // 2. Describe the worker
            if (instanceKey is not null)
            {
                var response = await service.DescribeWorkerAsync(
                    new() { Namespace = ns, WorkerInstanceKey = instanceKey }, rpcOptions);
                var heartbeat = response.WorkerInfo?.WorkerHeartbeat;
                Assert.NotNull(heartbeat);
                Assert.Equal(instanceKey, heartbeat.WorkerInstanceKey);
                Assert.Equal(queue, heartbeat.TaskQueue);
                Assert.NotNull(heartbeat.HeartbeatTime);
                var time = heartbeat.HeartbeatTime.ToDateTime();
                // 3. Recurring heartbeat
                if (firstHeartbeat is null)
                {
                    firstHeartbeat = time;
                }
                else if (time > firstHeartbeat)
                {
                    return null;
                }
            }
            await Task.Delay(TimeSpan.FromMilliseconds(250), deadline.Token);
        }
#pragma warning restore CS0612, CS0618
    }
}

[Workflow]
public class NoopWorkflow
{
    [WorkflowRun]
    public Task RunAsync() => Task.CompletedTask;
}
