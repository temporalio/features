use crate::harness::{Feature, FeatureContext, FeatureFuture, FeatureOutcome};
use anyhow::{Result, anyhow, ensure};
use std::time::Duration;
use temporalio_client::WorkflowGetResultOptions;
use temporalio_common::{
    RetryPolicy, protos::temporal::api::history::v1::history_event::Attributes,
};
use temporalio_macros::{activities, workflow, workflow_methods};
use temporalio_sdk::{
    LocalActivityOptions, WorkerOptions, WorkflowContext, WorkflowResult,
    activities::{ActivityContext, ActivityError},
    workflow_replayer::WorkflowReplayerOptions,
};

const RETRY_BACKOFF: Duration = Duration::from_secs(4);

#[workflow]
#[derive(Default)]
pub struct Workflow;

#[workflow_methods]
impl Workflow {
    #[run]
    pub async fn run(ctx: &mut WorkflowContext<Self>) -> WorkflowResult<String> {
        let result = ctx
            .execute_local_activity(
                Activities::fail_once,
                "retry-input".to_owned(),
                LocalActivityOptions::builder()
                    .schedule_to_close_timeout(Duration::from_secs(60))
                    .timer_backoff_threshold(Duration::from_secs(1))
                    .retry_policy(
                        RetryPolicy::builder()
                            .initial_interval(RETRY_BACKOFF)
                            .maximum_attempts(2)
                            .build(),
                    )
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
    pub async fn fail_once(ctx: ActivityContext, input: String) -> Result<String, ActivityError> {
        let attempt = ctx.info().attempt;
        if attempt == 1 {
            return Err(anyhow!("first attempt fails").into());
        }
        Ok(format!("{input}:{attempt}"))
    }
}

struct BackoffWithPersistentTimer;

impl Feature for BackoffWithPersistentTimer {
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
            let result = handle
                .get_result(WorkflowGetResultOptions::default())
                .await?;
            ensure!(
                result == "retry-input:2",
                "expected retry-input:2, got {result}"
            );
            let events = handle
                .fetch_history(Default::default())
                .into_events()
                .await?;
            let marker = events
                .iter()
                .find_map(|event| match &event.attributes {
                    Some(Attributes::MarkerRecordedEventAttributes(attrs))
                        if attrs.marker_name == "core_local_activity"
                            && attrs.failure.is_some() =>
                    {
                        Some(attrs)
                    }
                    _ => None,
                })
                .ok_or_else(|| anyhow!("no local activity failure marker recorded in history"))?;
            let timer = events
                .iter()
                .find(|event| {
                    matches!(
                        &event.attributes,
                        Some(Attributes::TimerStartedEventAttributes(attrs))
                            if attrs.workflow_task_completed_event_id == marker.workflow_task_completed_event_id
                                && attrs.start_to_fire_timeout.and_then(|d| Duration::try_from(d).ok())
                                    == Some(RETRY_BACKOFF)
                    )
                })
                .ok_or_else(|| {
                    anyhow!(
                        "no retry backoff timer started in the same workflow task as the failure marker"
                    )
                })?;
            ensure!(
                events.iter().any(|event| matches!(
                    &event.attributes,
                    Some(Attributes::TimerFiredEventAttributes(attrs))
                        if attrs.started_event_id == timer.event_id
                )),
                "retry backoff timer did not fire"
            );
            Ok(FeatureOutcome::Passed)
        })
    }
}

pub fn feature() -> Box<dyn Feature> {
    Box::new(BackoffWithPersistentTimer)
}
