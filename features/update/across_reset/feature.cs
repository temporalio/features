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
        WorkflowHandle? resetHandle = null;
        // 1. Reapplied and accepted (delta 2)
        // 2. Reapplied and rejected (delta -2)
        // 3. Reset before Update completion (delta 3)
        foreach (var delta in new[] { 2, -2, 3 })
        {
            var reject = delta < 0;
            var blocked = delta == 3;
            var started = await runner.Client.StartWorkflowAsync(
                (MyWorkflow wf) => wf.RunAsync(), runner.NewWorkflowOptions());
            var originalId = started.FirstExecutionRunId!;
            Assert.False(string.IsNullOrEmpty(originalId));
            var original = runner.Client.GetWorkflowHandle<MyWorkflow, int>(started.Id, originalId);
            var boundary = await WaitForEventAsync(original, e => e.WorkflowTaskCompletedEventAttributes != null);
            // 2. Enable Update A on the original run.
            if (reject)
            {
                await original.SignalAsync(wf => wf.EnableAsync());
                using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(10));
                while (!await original.QueryAsync(wf => wf.Enabled()))
                {
                    await Task.Delay(100, timeout.Token);
                }
            }
            // 3. Wait for acceptance without completing the Update.
            if (blocked)
            {
                await original.StartUpdateAsync(wf => wf.AddAsync(delta, true),
                    new(WorkflowUpdateStage.Accepted) { Id = UpdateId });
            }
            else
            {
                Assert.Equal(delta, await original.ExecuteUpdateAsync(
                    wf => wf.AddAsync(delta, false), new(UpdateId)));
            }
            // 2. Verify that the original run rejects Update B.
            if (reject)
            {
                var error = await Assert.ThrowsAsync<WorkflowUpdateFailedException>(() =>
                    original.ExecuteUpdateAsync(wf => wf.AddAsync(0, false), new(RejectedId)));
                Assert.Equal("InvalidDelta", Assert.IsType<ApplicationFailureException>(error.InnerException).ErrorType);
            }
            await CheckHistoryAsync(original, completed: !blocked, rejected: false);

            var request = new ResetWorkflowExecutionRequest
            {
                Namespace = runner.Client.Options.Namespace,
                WorkflowExecution = new WorkflowExecution { WorkflowId = original.Id, RunId = originalId },
                Reason = "verify Update reapplication",
                RequestId = Guid.NewGuid().ToString(),
                WorkflowTaskFinishEventId = boundary,
            };
            // 2. Exclude the enable signal so the reset run rejects Update A.
            if (reject)
            {
                request.ResetReapplyExcludeTypes.Add(ResetReapplyExcludeType.Signal);
            }
            var reset = await runner.Client.WorkflowService.ResetWorkflowExecutionAsync(request);
            Assert.False(string.IsNullOrEmpty(reset.RunId));
            Assert.NotEqual(originalId, reset.RunId);
            var handle = runner.Client.GetWorkflowHandle<MyWorkflow, int>(original.Id, reset.RunId);
            resetHandle = handle;
            var marker = (boundary, originalId, reset.RunId);
            var followUp = !reject && !blocked;
            var expected = reject ? 0 : delta;
            if (!reject)
            {
                await WaitForEventAsync(handle,
                    e => e.WorkflowExecutionUpdateAcceptedEventAttributes?.ProtocolInstanceId == UpdateId);
                // 3. Verify the Update is still pending before releasing it on the reset run.
                if (blocked)
                {
                    await CheckHistoryAsync(handle, completed: false, rejected: false, marker);
                    await handle.SignalAsync(wf => wf.ReleaseAsync());
                }
                Assert.Equal(delta, await handle.GetUpdateHandle<int>(UpdateId).GetResultAsync());
            }
            // 1. Send a fresh Update after the reapplied Update completes.
            if (followUp)
            {
                expected += 5;
                Assert.Equal(expected, await handle.ExecuteUpdateAsync(
                    wf => wf.AddAsync(5, false), new(FollowUpId)));
            }
            await handle.SignalAsync(wf => wf.FinishAsync());
            Assert.Equal(expected, await handle.GetResultAsync(followRuns: false));
            await CheckHistoryAsync(handle, completed: !reject, rejected: reject, marker, followUp);
        }
        return resetHandle;
    }

    private static async Task<long> WaitForEventAsync(WorkflowHandle handle, Func<HistoryEvent, bool> predicate)
    {
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(10));
        while (true)
        {
            var history = await handle.FetchHistoryAsync();
            if (history.Events.FirstOrDefault(predicate) is { } found)
            {
                return found.EventId;
            }
            await Task.Delay(100, timeout.Token);
        }
    }

    private static async Task CheckHistoryAsync(
        WorkflowHandle handle,
        bool completed,
        bool rejected,
        (long Boundary, string OriginalId, string ResetId)? marker = null,
        bool followUp = false)
    {
        long reset = 0, admitted = 0, accepted = 0, completion = 0;
        long followUpAccepted = 0, followUpCompleted = 0;
        foreach (var evt in (await handle.FetchHistoryAsync()).Events)
        {
            if (marker is { } m && evt.EventId == m.Boundary)
            {
                var failure = evt.WorkflowTaskFailedEventAttributes;
                Assert.NotNull(failure);
                Assert.Equal(WorkflowTaskFailedCause.ResetWorkflow, failure.Cause);
                Assert.Equal(m.OriginalId, failure.BaseRunId);
                Assert.Equal(m.ResetId, failure.NewRunId);
                reset = evt.EventId;
            }
            if (evt.WorkflowExecutionUpdateAdmittedEventAttributes is { } admission)
            {
                Assert.Equal(UpdateId, admission.Request.Meta.UpdateId);
                Assert.Equal(UpdateAdmittedEventOrigin.Reapply, admission.Origin);
                Assert.Equal(0, admitted);
                admitted = evt.EventId;
            }
            if (evt.WorkflowExecutionUpdateAcceptedEventAttributes is { } acceptance)
            {
                if (acceptance.ProtocolInstanceId == FollowUpId)
                {
                    Assert.True(followUp);
                    Assert.Equal(0, followUpAccepted);
                    followUpAccepted = evt.EventId;
                    continue;
                }
                Assert.Equal(UpdateId, acceptance.ProtocolInstanceId);
                Assert.Equal(0, accepted);
                accepted = evt.EventId;
            }
            if (evt.WorkflowExecutionUpdateCompletedEventAttributes is { } outcome)
            {
                if (followUpAccepted != 0 && outcome.AcceptedEventId == followUpAccepted)
                {
                    Assert.Equal(0, followUpCompleted);
                    followUpCompleted = evt.EventId;
                    continue;
                }
                Assert.Equal(accepted, outcome.AcceptedEventId);
                Assert.Equal(0, completion);
                completion = evt.EventId;
            }
            Assert.Null(evt.WorkflowExecutionUpdateRejectedEventAttributes);
        }
        Assert.Equal(marker?.Boundary ?? 0, reset);
        Assert.True(marker == null ? admitted == 0 : admitted > reset, "Unexpected admission history");
        Assert.True(rejected ? accepted == 0 : accepted > admitted, "Unexpected acceptance history");
        Assert.True(completed ? completion > accepted : completion == 0, "Unexpected completion history");
        if (followUp)
        {
            Assert.True(followUpAccepted > completion && followUpCompleted > followUpAccepted);
        }
    }
}
