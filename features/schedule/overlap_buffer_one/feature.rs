use crate::harness::{Feature, FeatureContext, FeatureFuture, FeatureOutcome};
use anyhow::{Context, Result};
use std::time::Duration;
use temporalio_client::{
    WorkflowExecutionInfo, WorkflowGetResultOptions, WorkflowHandle, WorkflowSignalOptions,
    schedules::{
        CreateScheduleOptions, ScheduleAction, ScheduleDescription, ScheduleOverlapPolicy,
        ScheduleRunningAction, ScheduleSpec,
    },
};
use temporalio_macros::{workflow, workflow_methods};
use temporalio_sdk::{
    SyncWorkflowContext, WorkerOptions, WorkflowContext, WorkflowResult,
    workflow_replayer::WorkflowReplayerOptions,
};

#[workflow]
#[derive(Default)]
pub struct Workflow {
    unblocked: bool,
}

#[workflow_methods]
impl Workflow {
    #[run]
    pub async fn run(ctx: &mut WorkflowContext<Self>) -> WorkflowResult<()> {
        ctx.wait_condition(|s| s.unblocked).await?;
        Ok(())
    }

    #[signal]
    pub fn unblock(&mut self, _ctx: &mut SyncWorkflowContext<Self>) {
        self.unblocked = true;
    }
}

struct OverlapBufferOne;

impl Feature for OverlapBufferOne {
    fn worker_options(&self, ctx: &FeatureContext) -> Result<Option<WorkerOptions>> {
        Ok(Some(
            WorkerOptions::new(ctx.task_queue.clone())
                .register_workflow::<Workflow>()?
                .build(),
        ))
    }

    fn replay_options(&self, ctx: &FeatureContext) -> Result<Option<WorkflowReplayerOptions>> {
        Ok(Some(ctx.replay_options::<Workflow>()?))
    }

    fn execute<'a>(&'a self, ctx: &'a FeatureContext) -> FeatureFuture<'a> {
        Box::pin(async move {
            // 1. Create a paused BUFFER_ONE schedule with a blocking workflow.
            let handle = ctx
                .client
                .create_schedule(
                    format!("schedule-overlap-buffer-one-{}", ctx.task_queue),
                    CreateScheduleOptions::builder()
                        .action(ScheduleAction::start_workflow(
                            Workflow::run,
                            (),
                            ctx.task_queue.clone(),
                            format!("wf-{}", ctx.task_queue),
                        ))
                        .spec(
                            ScheduleSpec::builder()
                                .intervals(vec![Duration::from_secs(3600).into()])
                                .build(),
                        )
                        .overlap_policy(ScheduleOverlapPolicy::BufferOne)
                        .paused(true)
                        .build(),
                )
                .await?;

            let schedule = &handle;
            let wait_for = |running, actions, buffered, skipped| async move {
                tokio::time::timeout(Duration::from_secs(10), async {
                    loop {
                        let desc = schedule.describe(Default::default()).await?;
                        if desc.running_actions().len() == running
                            && desc.action_count() == actions
                            && desc.raw().info.as_ref().is_some_and(|info| info.buffer_size == buffered)
                            && desc.overlap_skipped() == skipped
                        {
                            return Ok::<ScheduleDescription, anyhow::Error>(desc);
                        }
                        tokio::time::sleep(Duration::from_millis(100)).await;
                    }
                })
                .await
                .with_context(|| {
                    format!("expected {running} running, {actions} taken, {buffered} buffered, and {skipped} skipped actions")
                })?
            };

            let unblock = |execution: ScheduleRunningAction| async move {
                let workflow_handle = WorkflowHandle::<_, Workflow>::new(
                    ctx.client.clone(),
                    WorkflowExecutionInfo::builder()
                        .namespace(ctx.namespace.clone())
                        .workflow_id(execution.workflow_id.clone())
                        .run_id(execution.run_id.clone())
                        .build(),
                );
                workflow_handle
                    .signal(Workflow::unblock, (), WorkflowSignalOptions::default())
                    .await?;
                workflow_handle
                    .get_result(WorkflowGetResultOptions::default())
                    .await?;
                Ok::<(), anyhow::Error>(())
            };

            let result: Result<()> = async {
                // 2. Trigger once and verify one action is running.
                handle
                    .trigger(ScheduleOverlapPolicy::BufferOne, Default::default())
                    .await?;
                wait_for(1, 1, 0, 0).await?;

                // 3. Trigger twice more while the first action is running.
                //    Verify one is buffered and one is skipped due to overlap.
                handle
                    .trigger(ScheduleOverlapPolicy::BufferOne, Default::default())
                    .await?;
                wait_for(1, 1, 1, 0).await?;

                handle
                    .trigger(ScheduleOverlapPolicy::BufferOne, Default::default())
                    .await?;
                let first = wait_for(1, 1, 1, 1).await?.running_actions().remove(0);
                let first_run_id = first.run_id.clone();

                // 4. Unblock the first workflow, verify the buffered action starts a new run, then unblock it.
                //    Verify two actions were taken, none are buffered, and one was skipped due to overlap.
                unblock(first).await?;

                let second = wait_for(1, 2, 0, 1).await?.running_actions().remove(0);
                anyhow::ensure!(
                    second.run_id != first_run_id,
                    "Expected a different workflow run"
                );

                unblock(second).await?;

                wait_for(0, 2, 0, 1).await?;
                Ok(())
            }
            .await;

            let cleanup = handle.delete(Default::default()).await;
            result?;
            cleanup?;
            Ok(FeatureOutcome::Passed)
        })
    }
}

pub fn feature() -> Box<dyn Feature> {
    Box::new(OverlapBufferOne)
}
