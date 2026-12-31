use crate::harness::{Feature, FeatureContext, FeatureFuture, FeatureOutcome};
use anyhow::{Context, Result};
use futures::future::{Either, select};
use std::{pin::pin, time::Duration};
use temporalio_client::{WorkflowGetResultOptions, WorkflowSignalOptions};
use temporalio_common::protos::temporal::api::{
    common::v1::RetryPolicy, enums::v1::PendingActivityState,
};
use temporalio_macros::{activities, workflow, workflow_methods};
use temporalio_sdk::{
    ActivityCancellationType, ActivityExecutionError, ActivityOptions, ApplicationFailure,
    CancellableFuture, SyncWorkflowContext, WorkerOptions, WorkflowContext, WorkflowResult,
    activities::{ActivityContext, ActivityError},
    runtime::RuntimeOptions,
    workflow_replayer::WorkflowReplayerOptions,
};

pub struct Activities;

#[activities]
impl Activities {
    #[activity]
    pub async fn wait_for_cancellation(ctx: ActivityContext) -> Result<(), ActivityError> {
        let handle = ctx
            .workflow_handle::<Workflow>()
            .context("activity has no workflow execution")?;
        handle
            .signal(
                Workflow::activity_started,
                (),
                WorkflowSignalOptions::default(),
            )
            .await?;
        ctx.cancelled().await;
        // The Rust SDK's activity cancellation token does not expose the reason.
        let description = handle.describe(Default::default()).await?;
        description
            .raw_description
            .pending_activities
            .iter()
            .find(|activity| {
                activity.activity_id == ctx.info().activity_id
                    && activity.state == PendingActivityState::CancelRequested as i32
            })
            .context("expected a pending cancellation request for the activity")?;
        handle
            .signal(
                Workflow::activity_canceled,
                (),
                WorkflowSignalOptions::default(),
            )
            .await?;
        Err(ActivityError::cancelled())
    }
}

#[workflow]
#[derive(Default)]
pub struct Workflow {
    started: bool,
    canceled: bool,
}

#[workflow_methods]
impl Workflow {
    #[run]
    pub async fn run(ctx: &mut WorkflowContext<Self>) -> WorkflowResult<()> {
        let result = ctx.execute_activity(
            Activities::wait_for_cancellation,
            (),
            ActivityOptions::with_start_to_close_timeout(Duration::from_secs(30))
                .retry_policy(RetryPolicy {
                    maximum_attempts: 1,
                    ..Default::default()
                })
                .do_not_eagerly_execute(true)
                .cancellation_type(ActivityCancellationType::WaitCancellationCompleted)
                .build(),
        );
        ctx.wait_condition(|state| state.started).await?;
        result.cancel();
        match result.await {
            Err(ActivityExecutionError::Cancelled(_)) => {}
            Err(err) => return Err(ApplicationFailure::non_retryable(err).into()),
            Ok(()) => {
                return Err(ApplicationFailure::non_retryable(
                    "expected activity cancellation error",
                )
                .into());
            }
        }

        match select(
            pin!(ctx.wait_condition(|state| state.canceled)),
            pin!(ctx.timer(Duration::from_secs(5))),
        )
        .await
        {
            Either::Left((acknowledged, _)) => acknowledged?,
            Either::Right(_) => {
                return Err(ApplicationFailure::non_retryable(
                    "activity did not acknowledge cancellation",
                )
                .into());
            }
        }
        Ok(())
    }

    #[signal]
    pub fn activity_started(&mut self, _ctx: &mut SyncWorkflowContext<Self>) {
        self.started = true;
    }

    #[signal]
    pub fn activity_canceled(&mut self, _ctx: &mut SyncWorkflowContext<Self>) {
        self.canceled = true;
    }
}

struct CancelWithoutHeartbeat;

impl Feature for CancelWithoutHeartbeat {
    fn runtime_options(&self) -> Result<Option<RuntimeOptions>> {
        Ok(Some(
            RuntimeOptions::builder()
                .heartbeat_interval(Some(Duration::from_secs(1)))
                .build()
                .map_err(anyhow::Error::msg)?,
        ))
    }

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
            handle
                .get_result(WorkflowGetResultOptions::default())
                .await?;
            Ok(FeatureOutcome::Passed)
        })
    }
}

pub fn feature() -> Box<dyn Feature> {
    Box::new(CancelWithoutHeartbeat)
}
