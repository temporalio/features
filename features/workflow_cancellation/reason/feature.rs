use crate::harness::{Feature, FeatureContext, FeatureFuture, FeatureOutcome};
use anyhow::{Result, ensure};
use temporalio_client::{WorkflowCancelOptions, WorkflowGetResultOptions};
use temporalio_macros::{workflow, workflow_methods};
use temporalio_sdk::{
    WorkerOptions, WorkflowContext, WorkflowResult, workflow_replayer::WorkflowReplayerOptions,
};

const CANCEL_REASON: &str = "cancelled by the client";

#[workflow]
#[derive(Default)]
pub struct Workflow;

#[workflow_methods]
impl Workflow {
    #[run]
    pub async fn run(ctx: &mut WorkflowContext<Self>) -> WorkflowResult<String> {
        Ok(ctx.cancelled().await.unwrap_or_default())
    }
}

struct CancelReason;

impl Feature for CancelReason {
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
            let handle = ctx
                .client
                .start_workflow(Workflow::run, (), ctx.start_options())
                .await?;
            handle
                .cancel(
                    WorkflowCancelOptions::builder()
                        .reason(CANCEL_REASON)
                        .build(),
                )
                .await?;
            let result = handle
                .get_result(WorkflowGetResultOptions::default())
                .await?;
            ensure!(
                result == CANCEL_REASON,
                "workflow returned {result:?}, expected {CANCEL_REASON:?}"
            );
            Ok(FeatureOutcome::Passed)
        })
    }
}

pub fn feature() -> Box<dyn Feature> {
    Box::new(CancelReason)
}
