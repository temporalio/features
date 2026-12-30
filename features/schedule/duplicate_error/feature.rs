use crate::harness::{Feature, FeatureContext, FeatureFuture, FeatureOutcome};
use anyhow::ensure;
use std::time::Duration;
use temporalio_client::{
    schedules::{CreateScheduleOptions, ScheduleAction, ScheduleError, ScheduleSpec},
    tonic::Code,
};
use temporalio_macros::{workflow, workflow_methods};
use temporalio_sdk::{WorkflowContext, WorkflowResult};

#[workflow]
#[derive(Default)]
pub struct Workflow;

#[workflow_methods]
impl Workflow {
    #[run]
    pub async fn run(_ctx: &mut WorkflowContext<Self>) -> WorkflowResult<()> {
        Ok(())
    }
}

struct DuplicateScheduleError;

impl Feature for DuplicateScheduleError {
    fn execute<'a>(&'a self, ctx: &'a FeatureContext) -> FeatureFuture<'a> {
        Box::pin(async move {
            let schedule_id = format!("schedule-duplicate-error-{}", ctx.task_queue);
            let options = CreateScheduleOptions::builder()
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
                .paused(true)
                .build();

            let handle = ctx
                .client
                .create_schedule(&schedule_id, options.clone())
                .await?;
            let duplicate = ctx.client.create_schedule(&schedule_id, options).await;
            let cleanup = handle.delete(Default::default()).await;

            ensure!(
                matches!(&duplicate, Err(ScheduleError::Rpc(status)) if status.code() == Code::AlreadyExists),
                "expected AlreadyExists on duplicate schedule creation, got {duplicate:?}"
            );
            cleanup?;
            Ok(FeatureOutcome::Passed)
        })
    }
}

pub fn feature() -> Box<dyn Feature> {
    Box::new(DuplicateScheduleError)
}
