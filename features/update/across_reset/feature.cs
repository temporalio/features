namespace update.across_reset;

using Temporalio.Api.Enums.V1;
using Temporalio.Api.History.V1;
using Temporalio.Api.WorkflowService.V1;
using Temporalio.Client;
using Temporalio.Exceptions;
using Temporalio.Features.Harness;
using Temporalio.Worker;
using Temporalio.Workflows;
using Xunit;
using WorkflowExecution = Temporalio.Api.Common.V1.WorkflowExecution;

class Feature : IFeature
{
    private const string UpdateId = "test-update";
    private const string RejectedId = "rejected-on-original";
    private const string FollowUpId = "follow-up";

    [Workflow]
    class MyWorkflow
    {
        private int count;
        private bool enabled;
        private bool released;
        private bool finished;

        [WorkflowRun]
        public async Task<int> RunAsync()
        {
            await Workflow.WaitConditionAsync(() => finished);
            return count;
        }

        [WorkflowSignal]
        public Task EnableAsync()
        {
            enabled = true;
            return Task.CompletedTask;
        }

        [WorkflowQuery]
        public bool Enabled() => enabled;

        [WorkflowSignal]
        public Task ReleaseAsync()
        {
            released = true;
            return Task.CompletedTask;
        }

        [WorkflowSignal]
        public Task FinishAsync()
        {
            finished = true;
            return Task.CompletedTask;
        }

        [WorkflowUpdate]
        public async Task<int> AddAsync(int delta, bool blocked)
        {
            if (blocked)
            {
                await Workflow.WaitConditionAsync(() => released);
            }
            return count += delta;
        }

        [WorkflowUpdateValidator(nameof(AddAsync))]
        public void ValidateAdd(int delta, bool blocked)
        {
            if (delta == 0 || (delta < 0 && !enabled))
            {
                throw new ApplicationFailureException("invalid delta", "InvalidDelta", nonRetryable: true);
            }
        }
    }

    public void ConfigureWorker(Runner runner, TemporalWorkerOptions options) =>
        options.AddWorkflow<MyWorkflow>();

    public async Task<WorkflowHandle?> ExecuteAsync(Runner runner)
    {
        await ReappliedAndAcceptedAsync(runner);
        await ReappliedAndRejectedAsync(runner);
        return await ResetBeforeCompletionAsync(runner);
    }

    private static async Task ReappliedAndAcceptedAsync(Runner runner)
    {
        var (original, boundary) = await StartRunAsync(runner);
        Assert.Equal(2, await original.ExecuteUpdateAsync(wf => wf.AddAsync(2, false), new(UpdateId)));

        // Reset to before the original Update, then wait for it without resending it.
        var reset = await ResetRunAsync(runner, original, boundary);
        await WaitForAcceptanceAsync(reset);
        Assert.Equal(2, await reset.GetUpdateHandle<int>(UpdateId).GetResultAsync());
        Assert.Equal(7, await reset.ExecuteUpdateAsync(wf => wf.AddAsync(5, false), new(FollowUpId)));
        Assert.Equal(7, await FinishRunAsync(reset));

        // History distinguishes the reapplied Update from the fresh one and proves their order.
        var updates = await ReadUpdatesAsync(reset);
        Assert.Equal(2, updates.Count);
        var reapplied = updates[UpdateId];
        var fresh = updates[FollowUpId];
        Assert.True(boundary < reapplied.Admitted && reapplied.Admitted < reapplied.Accepted);
        Assert.True(reapplied.Accepted < reapplied.Completed);
        Assert.Equal(0, fresh.Admitted);
        Assert.True(reapplied.Completed < fresh.Accepted && fresh.Accepted < fresh.Completed);
    }

    private static async Task ReappliedAndRejectedAsync(Runner runner)
    {
        // On the original run, the signal allows Update A to complete but does not allow Update B.
        var (original, boundary) = await StartRunAsync(runner);
        await original.SignalAsync(wf => wf.EnableAsync());
        using (var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(30)))
        {
            while (!await original.QueryAsync(wf => wf.Enabled()))
            {
                await Task.Delay(100, timeout.Token);
            }
        }
        Assert.Equal(-2, await original.ExecuteUpdateAsync(wf => wf.AddAsync(-2, false), new(UpdateId)));
        var error = await Assert.ThrowsAsync<WorkflowUpdateFailedException>(() =>
            original.ExecuteUpdateAsync(wf => wf.AddAsync(0, false), new(RejectedId)));
        Assert.Equal("InvalidDelta", Assert.IsType<ApplicationFailureException>(error.InnerException).ErrorType);
        var originalUpdates = await ReadUpdatesAsync(original);
        Assert.Single(originalUpdates);
        var updateA = originalUpdates[UpdateId];
        Assert.Equal(0, updateA.Admitted);
        Assert.True(boundary < updateA.Accepted && updateA.Accepted < updateA.Completed);

        // Exclude the signal from reapplication so Update A is invalid on the reset run.
        var reset = await ResetRunAsync(runner, original, boundary, ResetReapplyExcludeType.Signal);
        Assert.Equal(0, await FinishRunAsync(reset));

        // Check the closed run: A was readmitted but never accepted or completed, and B is absent.
        var updates = await ReadUpdatesAsync(reset);
        Assert.Single(updates);
        var reapplied = updates[UpdateId];
        Assert.True(reapplied.Admitted > boundary);
        Assert.Equal(0, reapplied.Accepted);
        Assert.Equal(0, reapplied.Completed);
    }

    private static async Task<WorkflowHandle> ResetBeforeCompletionAsync(Runner runner)
    {
        // Leave the Update accepted but incomplete on the original run.
        var (original, boundary) = await StartRunAsync(runner);
        await original.StartUpdateAsync(wf => wf.AddAsync(3, true),
            new(WorkflowUpdateStage.Accepted) { Id = UpdateId });
        var originalUpdates = await ReadUpdatesAsync(original);
        Assert.Single(originalUpdates);
        var inFlight = originalUpdates[UpdateId];
        Assert.Equal(0, inFlight.Admitted);
        Assert.True(inFlight.Accepted > boundary);
        Assert.Equal(0, inFlight.Completed);

        // The same Update must still be incomplete after acceptance on the reset run.
        var reset = await ResetRunAsync(runner, original, boundary);
        await WaitForAcceptanceAsync(reset);
        var reapplied = (await ReadUpdatesAsync(reset))[UpdateId];
        Assert.True(boundary < reapplied.Admitted && reapplied.Admitted < reapplied.Accepted);
        Assert.Equal(0, reapplied.Completed);

        // Release only the reset run and verify that the Update changes state once.
        await reset.SignalAsync(wf => wf.ReleaseAsync());
        Assert.Equal(3, await reset.GetUpdateHandle<int>(UpdateId).GetResultAsync());
        Assert.Equal(3, await FinishRunAsync(reset));
        var updates = await ReadUpdatesAsync(reset);
        Assert.Single(updates);
        Assert.True(updates[UpdateId].Completed > reapplied.Accepted);
        return reset;
    }

    private static async Task<(WorkflowHandle<MyWorkflow, int> Original, long Boundary)> StartRunAsync(Runner runner)
    {
        var started = await runner.Client.StartWorkflowAsync(
            (MyWorkflow wf) => wf.RunAsync(), runner.NewWorkflowOptions());
        var originalId = started.FirstExecutionRunId!;
        Assert.False(string.IsNullOrEmpty(originalId));
        var original = runner.Client.GetWorkflowHandle<MyWorkflow, int>(started.Id, originalId);
        var initial = await WaitForEventAsync(original, e => e.WorkflowTaskCompletedEventAttributes != null);
        return (original, initial.EventId);
    }

    private static async Task<WorkflowHandle<MyWorkflow, int>> ResetRunAsync(
        Runner runner, WorkflowHandle<MyWorkflow, int> original, long boundary, params ResetReapplyExcludeType[] excludes)
    {
        var request = new ResetWorkflowExecutionRequest
        {
            Namespace = runner.Client.Options.Namespace,
            WorkflowExecution = new WorkflowExecution { WorkflowId = original.Id, RunId = original.RunId },
            Reason = "verify Update reapplication",
            RequestId = Guid.NewGuid().ToString(),
            WorkflowTaskFinishEventId = boundary,
        };
        request.ResetReapplyExcludeTypes.AddRange(excludes);
        var reset = await runner.Client.WorkflowService.ResetWorkflowExecutionAsync(request);
        Assert.False(string.IsNullOrEmpty(reset.RunId));
        Assert.NotEqual(original.RunId, reset.RunId);
        var handle = runner.Client.GetWorkflowHandle<MyWorkflow, int>(original.Id, reset.RunId);
        var marker = await WaitForEventAsync(handle, e => e.EventId == boundary);
        var failure = marker.WorkflowTaskFailedEventAttributes;
        Assert.NotNull(failure);
        Assert.Equal(WorkflowTaskFailedCause.ResetWorkflow, failure.Cause);
        Assert.Equal(original.RunId, failure.BaseRunId);
        Assert.Equal(reset.RunId, failure.NewRunId);
        return handle;
    }

    private static async Task<int> FinishRunAsync(WorkflowHandle<MyWorkflow, int> run)
    {
        await run.SignalAsync(wf => wf.FinishAsync());
        return await run.GetResultAsync(followRuns: false);
    }

    private static Task<HistoryEvent> WaitForAcceptanceAsync(WorkflowHandle run) =>
        WaitForEventAsync(run, e => e.WorkflowExecutionUpdateAcceptedEventAttributes?.ProtocolInstanceId == UpdateId);

    private static async Task<HistoryEvent> WaitForEventAsync(WorkflowHandle handle, Func<HistoryEvent, bool> predicate)
    {
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(30));
        while (true)
        {
            var history = await handle.FetchHistoryAsync();
            if (history.Events.FirstOrDefault(predicate) is { } found)
            {
                return found;
            }
            await Task.Delay(100, timeout.Token);
        }
    }

    private sealed class UpdateEvents
    {
        public long Admitted { get; set; }
        public long Accepted { get; set; }
        public long Completed { get; set; }
    }

    private static async Task<Dictionary<string, UpdateEvents>> ReadUpdatesAsync(WorkflowHandle handle)
    {
        var updates = new Dictionary<string, UpdateEvents>();
        var accepted = new Dictionary<long, UpdateEvents>();

        UpdateEvents EventsFor(string id)
        {
            if (!updates.TryGetValue(id, out var events))
            {
                updates.Add(id, events = new());
            }
            return events;
        }

        foreach (var evt in (await handle.FetchHistoryAsync()).Events)
        {
            if (evt.WorkflowExecutionUpdateAdmittedEventAttributes is { } admission)
            {
                Assert.Equal(UpdateAdmittedEventOrigin.Reapply, admission.Origin);
                var events = EventsFor(admission.Request.Meta.UpdateId);
                Assert.Equal(0, events.Admitted);
                events.Admitted = evt.EventId;
            }
            if (evt.WorkflowExecutionUpdateAcceptedEventAttributes is { } acceptance)
            {
                var events = EventsFor(acceptance.ProtocolInstanceId);
                Assert.Equal(0, events.Accepted);
                events.Accepted = evt.EventId;
                accepted.Add(evt.EventId, events);
            }
            if (evt.WorkflowExecutionUpdateCompletedEventAttributes is { } outcome)
            {
                var events = accepted[outcome.AcceptedEventId];
                Assert.Equal(0, events.Completed);
                events.Completed = evt.EventId;
            }
            Assert.Null(evt.WorkflowExecutionUpdateRejectedEventAttributes);
        }
        return updates;
    }
}
