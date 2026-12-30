use crate::harness::{Feature, FeatureContext, FeatureFuture, FeatureOutcome};
use crate::search_attributes::{check_stage, check_started, matches_values, start_options};
use anyhow::Result;
use temporalio_client::WorkflowGetResultOptions;
use temporalio_common::error::ApplicationFailure;
use temporalio_macros::{workflow, workflow_methods};
use temporalio_sdk::{
    WorkerOptions, WorkflowContext, WorkflowResult, workflow_replayer::WorkflowReplayerOptions,
};

#[workflow]
#[derive(Default)]
pub struct SetWorkflow;

#[workflow_methods]
impl SetWorkflow {
    #[run]
    pub async fn run(ctx: &mut WorkflowContext<Self>) -> WorkflowResult<()> {
        // 1. Workflow info
        if !matches_values(&ctx.search_attributes(), Some(("old", 1))) {
            return Err(ApplicationFailure::non_retryable(
                "Unexpected initial typed workflow search attributes",
            )
            .into());
        }
        Ok(())
    }
}

struct SearchAttributeFeature;

pub fn feature() -> Box<dyn Feature> {
    Box::new(SearchAttributeFeature)
}

impl Feature for SearchAttributeFeature {
    fn worker_options(&self, ctx: &FeatureContext) -> Result<Option<WorkerOptions>> {
        Ok(Some(
            WorkerOptions::new(ctx.task_queue.clone())
                .register_workflow::<SetWorkflow>()?
                .build(),
        ))
    }

    fn replay_options(&self, ctx: &FeatureContext) -> Result<Option<WorkflowReplayerOptions>> {
        Ok(Some(ctx.replay_options::<SetWorkflow>()?))
    }

    fn execute<'a>(&'a self, ctx: &'a FeatureContext) -> FeatureFuture<'a> {
        Box::pin(async move {
            let handle = ctx
                .client
                .start_workflow(SetWorkflow::run, (), start_options(ctx))
                .await?;
            handle
                .get_result(WorkflowGetResultOptions::default())
                .await?;
            // 2. Describe; 3. Visibility
            check_stage(&ctx.client, &handle, Some(("old", 1))).await?;
            // 2. History
            let events = handle
                .fetch_history(Default::default())
                .into_events()
                .await?;
            check_started(&events)?;
            Ok(FeatureOutcome::Passed)
        })
    }
}
