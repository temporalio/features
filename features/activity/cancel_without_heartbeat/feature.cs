namespace activity.cancel_without_heartbeat;

using Temporalio.Activities;
using Temporalio.Client;
using Temporalio.Exceptions;
using Temporalio.Features.Harness;
using Temporalio.Runtime;
using Temporalio.Worker;
using Temporalio.Workflows;

class Feature : IFeature
{
    public void ConfigureClient(Runner runner, TemporalClientConnectOptions options) =>
        options.Runtime = new TemporalRuntime(new()
        {
            WorkerHeartbeatInterval = TimeSpan.FromSeconds(1),
        });

    public void ConfigureWorker(Runner runner, TemporalWorkerOptions options) =>
        options.AddWorkflow<MyWorkflow>().AddAllActivities(new MyActivities());

    [Workflow]
    class MyWorkflow
    {
        private bool started;
        private bool canceled;

        [WorkflowRun]
        public async Task RunAsync()
        {
            using var activityCancel = CancellationTokenSource.CreateLinkedTokenSource(Workflow.CancellationToken);
            var result = Workflow.ExecuteActivityAsync(
                (MyActivities act) => act.WaitForCancellationAsync(),
                new()
                {
                    StartToCloseTimeout = TimeSpan.FromSeconds(30),
                    RetryPolicy = new() { MaximumAttempts = 1 },
                    DisableEagerActivityExecution = true,
                    CancellationType = ActivityCancellationType.WaitCancellationCompleted,
                    CancellationToken = activityCancel.Token,
                });

            await Workflow.WaitConditionAsync(() => started);
            activityCancel.Cancel();
            try
            {
                await result;
                throw new ApplicationFailureException("Expected activity cancellation error");
            }
            catch (ActivityFailureException e) when (e.InnerException is CanceledFailureException)
            {
            }

            if (!await Workflow.WaitConditionAsync(() => canceled, TimeSpan.FromSeconds(5)))
            {
                throw new ApplicationFailureException("Activity did not acknowledge cancellation");
            }
        }

        [WorkflowSignal]
        public Task ActivityStartedAsync()
        {
            started = true;
            return Task.CompletedTask;
        }

        [WorkflowSignal]
        public Task ActivityCanceledAsync()
        {
            canceled = true;
            return Task.CompletedTask;
        }
    }

    class MyActivities
    {
        [Activity]
        public async Task WaitForCancellationAsync()
        {
            var context = ActivityExecutionContext.Current;
            var handle = context.TemporalClient.GetWorkflowHandle<MyWorkflow>(
                context.Info.WorkflowId!, context.Info.WorkflowRunId);
            await handle.SignalAsync(wf => wf.ActivityStartedAsync());
            try
            {
                await Task.Delay(Timeout.InfiniteTimeSpan, context.CancellationToken);
            }
            catch (OperationCanceledException)
            {
                if (context.CancellationDetails is not { IsCancelRequested: true, IsTimedOut: false })
                {
                    throw new ApplicationFailureException("Expected a cancellation request, not a timeout");
                }
                await handle.SignalAsync(wf => wf.ActivityCanceledAsync());
                throw;
            }
        }
    }
}
