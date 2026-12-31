use crate::harness::{Feature, FeatureContext, FeatureFuture, FeatureOutcome};
use anyhow::{Result, anyhow, ensure};
use std::time::Duration;
use temporalio_client::{WorkflowGetResultOptions, WorkflowSignalOptions};
use temporalio_common::{
    RetryPolicy,
    protos::temporal::api::{
        failure::v1::failure::FailureInfo, history::v1::history_event::Attributes,
    },
};
use temporalio_macros::{activities, workflow, workflow_methods};
use temporalio_sdk::{
    ActivityCancellationType, ActivityExecutionError, ApplicationFailure, CancellableFuture,
    LocalActivityOptions, SyncWorkflowContext, WorkerOptions, WorkflowContext, WorkflowResult,
    activities::{ActivityContext, ActivityError},
    workflow_replayer::WorkflowReplayerOptions,
};

#[workflow]
#[derive(Default)]
pub struct Workflow {
    started: bool,
    cancelled: bool,
}

#[workflow_methods]
impl Workflow {
    #[run]
    pub async fn run(ctx: &mut WorkflowContext<Self>) -> WorkflowResult<String> {
        let execution = ctx.execute_local_activity(
            Activities::cancellable_activity,
            (),
            LocalActivityOptions::builder()
                .schedule_to_close_timeout(Duration::from_secs(45))
                .retry_policy(RetryPolicy::builder().maximum_attempts(1).build())
                .cancel_type(ActivityCancellationType::TryCancel)
                .build(),
        );
        ctx.wait_condition(|state| state.started).await?;
        execution.cancel();
        match execution.await {
            Err(ActivityExecutionError::Cancelled(_)) => {}
            Err(err) => return Err(err.into()),
            Ok(()) => {
                return Err(ApplicationFailure::non_retryable(
                    "expected local activity cancellation",
                )
                .into());
            }
        }
        ctx.wait_condition(|state| state.cancelled).await?;
        Ok("cancelled".to_owned())
    }

    #[signal]
    pub fn activity_started(&mut self, _ctx: &mut SyncWorkflowContext<Self>) {
        self.started = true;
    }

    #[signal]
    pub fn activity_cancelled(&mut self, _ctx: &mut SyncWorkflowContext<Self>) {
        self.cancelled = true;
    }
}

pub struct Activities;

#[activities]
impl Activities {
    #[activity]
    pub async fn cancellable_activity(ctx: ActivityContext) -> Result<(), ActivityError> {
        let handle = ctx
            .workflow_handle::<Workflow>()
            .ok_or_else(|| anyhow!("missing workflow handle for local activity"))?;
        handle
            .signal(
                Workflow::activity_started,
                (),
                WorkflowSignalOptions::default(),
            )
            .await
            .map_err(anyhow::Error::from)?;
        ctx.cancelled().await;
        handle
            .signal(
                Workflow::activity_cancelled,
                (),
                WorkflowSignalOptions::default(),
            )
            .await
            .map_err(anyhow::Error::from)?;
        handle
            .get_result(WorkflowGetResultOptions::default())
            .await
            .map_err(anyhow::Error::from)?;
        Ok(())
    }
}

struct CancelTryCancel;

impl Feature for CancelTryCancel {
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
                    == "cancelled",
                "expected cancelled local activity result"
            );
            let events = handle
                .fetch_history(Default::default())
                .into_events()
                .await?;
            ensure!(
                !events.iter().any(|event| matches!(
                    event.attributes,
                    Some(Attributes::ActivityTaskCancelRequestedEventAttributes(_))
                )),
                "unexpected server-side activity cancellation"
            );
            ensure!(
                events.iter().any(|event| matches!(
                    &event.attributes,
                    Some(Attributes::MarkerRecordedEventAttributes(marker))
                        if marker.marker_name == "core_local_activity" && matches!(
                            marker.failure.as_ref().and_then(|failure| failure.failure_info.as_ref()),
                            Some(FailureInfo::CanceledFailureInfo(_))
                        )
                )),
                "no cancelled local activity marker recorded in history"
            );
            Ok(FeatureOutcome::Passed)
        })
    }
}

pub fn feature() -> Box<dyn Feature> {
    Box::new(CancelTryCancel)
}
