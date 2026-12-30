namespace activity.standalone_cancel;

using Temporalio.Activities;
using Temporalio.Api.Enums.V1;
using Temporalio.Client;
using Temporalio.Exceptions;
using Temporalio.Features.Harness;
using Temporalio.Worker;

class Feature : IFeature
{
    public void ConfigureWorker(Runner runner, TemporalWorkerOptions options) =>
        options.AddAllActivities<MyActivities>(null);

    public async Task<WorkflowHandle?> ExecuteAsync(Runner runner)
    {
        // 1. Start the heartbeating standalone activity.
        var handle = await runner.Client.StartActivityAsync(
            () => MyActivities.HeartbeatUntilCanceled(),
            new(Guid.NewGuid().ToString(), runner.WorkerOptions.TaskQueue!)
            {
                StartToCloseTimeout = TimeSpan.FromMinutes(1),
                HeartbeatTimeout = TimeSpan.FromSeconds(5),
                RetryPolicy = new() { MaximumAttempts = 1 },
            });

        // 2. Wait for a recorded heartbeat from the running activity.
        using var ready = new CancellationTokenSource(TimeSpan.FromSeconds(30));
        var describeOptions = new ActivityDescribeOptions { Rpc = new() { CancellationToken = ready.Token } };
        while (true)
        {
            var desc = await handle.DescribeAsync(describeOptions);
            if (desc.Status == ActivityExecutionStatus.Running && desc.TotalHeartbeatCount > 0)
            {
                break;
            }
            await Task.Delay(100, ready.Token);
        }

        // 3. Cancel the activity through its handle.
        await handle.CancelAsync();

        // 4. Assert the handle result fails with cancellation.
        var error = await Assert.ThrowsAsync<ActivityFailedException>(() => handle.GetResultAsync());
        Assert.IsType<CanceledFailureException>(error.InnerException);

        // 5. Assert the terminal status is Canceled.
        Assert.Equal(ActivityExecutionStatus.Canceled, (await handle.DescribeAsync()).Status);
        return null;
    }

    class MyActivities
    {
        [Activity]
        public static async Task HeartbeatUntilCanceled()
        {
            var context = ActivityExecutionContext.Current;
            while (true)
            {
                context.Heartbeat("running");
                await Task.Delay(100, context.CancellationToken);
            }
        }
    }
}
