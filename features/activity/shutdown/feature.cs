namespace activity.shutdown;

using System;
using System.Threading;
using System.Threading.Tasks;
using Temporalio.Activities;
using Temporalio.Api.Enums.V1;
using Temporalio.Client;
using Temporalio.Exceptions;
using Temporalio.Features.Harness;
using Temporalio.Worker;
using Temporalio.Workflows;
using Xunit;

class Feature : IFeature
{
    private readonly MyActivities activities = new();

    public void ConfigureWorker(Runner runner, TemporalWorkerOptions options)
    {
        options.AddWorkflow<MyWorkflow>().AddAllActivities(activities);
        options.GracefulShutdownTimeout = TimeSpan.FromSeconds(1);
    }

    public async Task<WorkflowHandle?> ExecuteAsync(Runner runner)
    {
        var handle = await runner.StartSingleParameterlessWorkflowAsync();
        
        // Stop the worker only after it is running all three activities.
        // Otherwise the restarted worker can pick them up and they wait out their timeout.
        await Task.WhenAll(
            activities.CancelSuccessStarted.Task,
            activities.CancelFailureStarted.Task,
            activities.CancelIgnoreStarted.Task).
            WaitAsync(TimeSpan.FromSeconds(5));

        await runner.StopWorker();
        runner.StartWorker();
        return handle;
    }

    [Workflow]
    class MyWorkflow
    {
        [WorkflowRun]
        public async Task<string> RunAsync()
        {
            var gracefulOptions = new ActivityOptions
            {
                ScheduleToCloseTimeout = TimeSpan.FromSeconds(30),
                RetryPolicy = new() { MaximumAttempts = 1 },
            };
            var ignoreOptions = new ActivityOptions
            {
                // Long enough for a slow pickup, shorter than CancelIgnore's 15s sleep.
                ScheduleToCloseTimeout = TimeSpan.FromSeconds(10),
                RetryPolicy = new() { MaximumAttempts = 1 },
            };

            var fut = Workflow.ExecuteActivityAsync((MyActivities act) => act.CancelSuccess(), gracefulOptions);
            var fut1 = Workflow.ExecuteActivityAsync((MyActivities act) => act.CancelFailure(), gracefulOptions);
            var fut2 = Workflow.ExecuteActivityAsync((MyActivities act) => act.CancelIgnore(), ignoreOptions);

            await fut;

            var exc1 = await Assert.ThrowsAsync<ActivityFailureException>(() => fut1);
            Assert.Contains("worker is shutting down", exc1.InnerException?.Message);

            var exc2 = await Assert.ThrowsAsync<ActivityFailureException>(() => fut2);
            var timeoutFailure = Assert.IsType<TimeoutFailureException>(exc2.InnerException);
            Assert.Equal(TimeoutType.ScheduleToClose, timeoutFailure.TimeoutType);

            return "done";
        }
    }

    class MyActivities
    {
        public TaskCompletionSource CancelSuccessStarted { get; } =
            new(TaskCreationOptions.RunContinuationsAsynchronously);

        public TaskCompletionSource CancelFailureStarted { get; } =
            new(TaskCreationOptions.RunContinuationsAsynchronously);

        public TaskCompletionSource CancelIgnoreStarted { get; } =
            new(TaskCreationOptions.RunContinuationsAsynchronously);

        [Activity]
        public async Task CancelSuccess()
        {
            CancelSuccessStarted.TrySetResult();
            try
            {
                await Task.Delay(Timeout.Infinite, ActivityExecutionContext.Current.WorkerShutdownToken);
            }
            catch (OperationCanceledException)
            {
            }
        }

        [Activity]
        public async Task CancelFailure()
        {
            CancelFailureStarted.TrySetResult();
            try
            {
                await Task.Delay(Timeout.Infinite, ActivityExecutionContext.Current.WorkerShutdownToken);
            }
            catch (OperationCanceledException)
            {
                throw new ApplicationFailureException("worker is shutting down");
            }
        }

        [Activity]
        public async Task CancelIgnore()
        {
            CancelIgnoreStarted.TrySetResult();
            await Task.Delay(TimeSpan.FromSeconds(15));
        }
    }
}