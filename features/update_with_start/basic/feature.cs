namespace update_with_start.basic;

using System;
using System.Linq;
using System.Threading.Tasks;
using Temporalio.Api.Enums.V1;
using Temporalio.Client;
using Temporalio.Exceptions;
using Temporalio.Features.Harness;
using Temporalio.Worker;
using Temporalio.Workflows;

class Feature : IFeature
{
    [Workflow]
    class MyWorkflow
    {
        private readonly string state;
        private int counter;
        private bool finished;

        [WorkflowInit]
        public MyWorkflow(string initial)
        {
            state = initial;
        }

        [WorkflowRun]
        public async Task<string> RunAsync(string initial)
        {
            await Workflow.WaitConditionAsync(() => finished);
            return $"{state}:{counter}";
        }

        [WorkflowUpdate]
        public Task<string> AddAsync(int delta)
        {
            counter += delta;
            return Task.FromResult($"{state}:{counter}");
        }

        [WorkflowUpdateValidator(nameof(AddAsync))]
        public void ValidateAdd(int delta)
        {
            if (delta < 0)
            {
                throw new ApplicationFailureException($"delta must be non-negative: {delta}", errorType: "InvalidDelta");
            }
        }

        [WorkflowSignal]
        public Task FinishAsync()
        {
            finished = true;
            return Task.CompletedTask;
        }
    }

    public void ConfigureWorker(Runner runner, TemporalWorkerOptions options) =>
        options.AddWorkflow<MyWorkflow>();

    public async Task<WorkflowHandle?> ExecuteAsync(Runner runner)
    {
        await runner.SkipIfUpdateNotSupportedAsync();

        var wfId = $"update-with-start-{Guid.NewGuid()}";
        var taskQueue = runner.WorkerOptions.TaskQueue!;

        // 1. New run
        var startOp1 = WithStartWorkflowOperation.Create(
            (MyWorkflow wf) => wf.RunAsync("start-1"),
            new(wfId, taskQueue)
            {
                ExecutionTimeout = TimeSpan.FromMinutes(1),
                IdConflictPolicy = WorkflowIdConflictPolicy.UseExisting,
            });
        var res1 = await runner.Client.ExecuteUpdateWithStartWorkflowAsync(
            (MyWorkflow wf) => wf.AddAsync(1),
            new(startOp1));
        Assert.Equal("start-1:1", res1);
        var run1 = await startOp1.GetHandleAsync();
        Assert.Equal(wfId, run1.Id);
        var run1Id = run1.FirstExecutionRunId;
        Assert.False(string.IsNullOrEmpty(run1Id));

        // 2. USE_EXISTING attaches to existing run without applying replacement start input
        var startOp2 = WithStartWorkflowOperation.Create(
            (MyWorkflow wf) => wf.RunAsync("start-replacement"),
            new(wfId, taskQueue)
            {
                ExecutionTimeout = TimeSpan.FromMinutes(1),
                IdConflictPolicy = WorkflowIdConflictPolicy.UseExisting,
            });
        var res2 = await runner.Client.ExecuteUpdateWithStartWorkflowAsync(
            (MyWorkflow wf) => wf.AddAsync(2),
            new(startOp2));
        Assert.Equal("start-1:3", res2);
        var run2 = await startOp2.GetHandleAsync();
        Assert.Equal(run1Id, run2.FirstExecutionRunId);

        // 3. FAIL fails on already-running workflow and leaves it untouched
        var startOpFail = WithStartWorkflowOperation.Create(
            (MyWorkflow wf) => wf.RunAsync("start-fail"),
            new(wfId, taskQueue)
            {
                ExecutionTimeout = TimeSpan.FromMinutes(1),
                IdConflictPolicy = WorkflowIdConflictPolicy.Fail,
            });
        await Assert.ThrowsAsync<WorkflowAlreadyStartedException>(() =>
            runner.Client.ExecuteUpdateWithStartWorkflowAsync(
                (MyWorkflow wf) => wf.AddAsync(10),
                new(startOpFail)));

        // 4. Duplicate Update ID applies the state change only once
        var dedupeUpdateId = "update-with-start-dedupe";
        for (var i = 0; i < 2; i++)
        {
            var startOpDedupe = WithStartWorkflowOperation.Create(
                (MyWorkflow wf) => wf.RunAsync("start-dedupe"),
                new(wfId, taskQueue)
                {
                    ExecutionTimeout = TimeSpan.FromMinutes(1),
                    IdConflictPolicy = WorkflowIdConflictPolicy.UseExisting,
                });
            var resDedupe = await runner.Client.ExecuteUpdateWithStartWorkflowAsync(
                (MyWorkflow wf) => wf.AddAsync(5),
                new(startOpDedupe) { Id = dedupeUpdateId });
            Assert.Equal("start-1:8", resDedupe);
        }

        // 5. Validator rejection returns an error and records no WorkflowExecutionUpdateAccepted event
        var rejectWfId = $"update-with-start-reject-{Guid.NewGuid()}";
        var startOpReject = WithStartWorkflowOperation.Create(
            (MyWorkflow wf) => wf.RunAsync("start-reject"),
            new(rejectWfId, taskQueue)
            {
                ExecutionTimeout = TimeSpan.FromMinutes(1),
                IdConflictPolicy = WorkflowIdConflictPolicy.Fail,
            });
        var rejectEx = await Assert.ThrowsAsync<WorkflowUpdateFailedException>(() =>
            runner.Client.ExecuteUpdateWithStartWorkflowAsync(
                (MyWorkflow wf) => wf.AddAsync(-1),
                new(startOpReject)));
        var appFailure = Assert.IsType<ApplicationFailureException>(rejectEx.InnerException);
        Assert.Equal("InvalidDelta", appFailure.ErrorType);

        var rejectRun = await startOpReject.GetHandleAsync();
        await rejectRun.SignalAsync(wf => wf.FinishAsync());
        Assert.Equal("start-reject:0", await rejectRun.GetResultAsync());

        var rejectHistory = await rejectRun.FetchHistoryAsync();
        Assert.DoesNotContain(
            rejectHistory.Events,
            e => e.EventType == EventType.WorkflowExecutionUpdateAccepted);
        Assert.DoesNotContain(
            rejectHistory.Events,
            e => e.EventType == EventType.WorkflowExecutionUpdateRejected);

        // Finish wf-1 and verify final state + history
        await run1.SignalAsync(wf => wf.FinishAsync());
        Assert.Equal("start-1:8", await run1.GetResultAsync());

        var history = await run1.FetchHistoryAsync();
        Assert.DoesNotContain(
            history.Events,
            e => e.EventType == EventType.WorkflowExecutionUpdateRejected);
        Assert.Equal(
            3,
            history.Events.Count(e => e.EventType == EventType.WorkflowExecutionUpdateCompleted));

        return run1;
    }
}
