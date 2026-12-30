use crate::harness::{Feature, FeatureContext, FeatureFuture, FeatureOutcome};
use anyhow::{Context, Result, ensure};
use std::time::Duration;
use temporalio_client::WorkflowGetResultOptions;
use temporalio_common::protos::temporal::api::history::v1::history_event::Attributes;
use temporalio_macros::{activities, workflow, workflow_methods};
use temporalio_sdk::{
    LocalActivityOptions, WorkerOptions, WorkflowContext, WorkflowResult,
    activities::{ActivityContext, ActivityError},
    workflow_replayer::WorkflowReplayerOptions,
};

#[workflow]
#[derive(Default)]
pub struct Workflow;

#[workflow_methods]
impl Workflow {
    #[run]
    pub async fn run(ctx: &mut WorkflowContext<Self>) -> WorkflowResult<String> {
        let result = ctx
            .execute_local_activity(
                Activities::echo,
                (),
                LocalActivityOptions::builder()
                    .start_to_close_timeout(Duration::from_secs(60))
                    .build(),
            )
            .await?;
        Ok(result)
    }
}

pub struct Activities;

#[activities]
impl Activities {
    #[activity]
    pub async fn echo(_ctx: ActivityContext) -> Result<String, ActivityError> {
        Ok("echo".to_owned())
    }
}

struct CompleteImmediately;

impl Feature for CompleteImmediately {
    fn worker_options(&self, ctx: &FeatureContext) -> Result<Option<WorkerOptions>> {
        Ok(Some(
            WorkerOptions::new(ctx.task_queue.clone())
                .register_workflow::<Workflow>()?
                .register_activities(Activities)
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
            ensure!(
                handle
                    .get_result(WorkflowGetResultOptions::default())
                    .await?
                    == "echo",
                "unexpected local activity result"
            );
            let events = handle
                .fetch_history(Default::default())
                .into_events()
                .await?;
            let first_completed = events
                .iter()
                .find(|event| {
                    matches!(
                        event.attributes,
                        Some(Attributes::WorkflowTaskCompletedEventAttributes(_))
                    )
                })
                .context("no completed workflow task recorded in history")?;
            let marker = events
                .iter()
                .find_map(|event| match &event.attributes {
                    Some(Attributes::MarkerRecordedEventAttributes(attrs))
                        if attrs.marker_name == "core_local_activity" =>
                    {
                        Some(attrs)
                    }
                    _ => None,
                })
                .context("no local activity marker recorded in history")?;
            ensure!(
                marker.workflow_task_completed_event_id == first_completed.event_id,
                "local activity marker was not recorded by the first completed workflow task"
            );
            Ok(FeatureOutcome::Passed)
        })
    }
}

pub fn feature() -> Box<dyn Feature> {
    Box::new(CompleteImmediately)
}
