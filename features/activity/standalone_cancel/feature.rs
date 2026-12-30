use crate::harness::{Feature, FeatureContext, FeatureFuture, FeatureOutcome};
use anyhow::{Result, ensure};
use std::time::Duration;
use temporalio_client::{
    ActivityCancelOptions, ActivityDescribeOptions, ActivityExecutionInfoLike,
    ActivityExecutionStatus, ActivityStartOptions, RetryPolicy, errors::ActivityResultError,
};
use temporalio_macros::activities;
use temporalio_sdk::{
    WorkerOptions,
    activities::{ActivityContext, ActivityError},
};

pub struct Activities;

#[activities]
impl Activities {
    #[activity]
    pub async fn heartbeat_until_canceled(ctx: ActivityContext) -> Result<(), ActivityError> {
        loop {
            ctx.record_heartbeat("running".to_owned()).await?;
            tokio::select! {
                _ = ctx.cancelled() => return Err(ActivityError::cancelled()),
                _ = tokio::time::sleep(Duration::from_millis(100)) => {}
            }
        }
    }
}

struct StandaloneActivityCancellation;

impl Feature for StandaloneActivityCancellation {
    fn worker_options(&self, ctx: &FeatureContext) -> Result<Option<WorkerOptions>> {
        Ok(Some(
            WorkerOptions::new(ctx.task_queue.clone())
                .register_activities(Activities)
                .build(),
        ))
    }

    fn execute<'a>(&'a self, ctx: &'a FeatureContext) -> FeatureFuture<'a> {
        Box::pin(async move {
            // 1. Start the heartbeating standalone activity.
            let options = ActivityStartOptions::with_start_to_close_timeout(
                ctx.task_queue.clone(),
                ctx.task_queue.clone(),
                Duration::from_secs(60),
            )
            .heartbeat_timeout(Duration::from_secs(5))
            .retry_policy(RetryPolicy::builder().maximum_attempts(1).build())
            .build();
            let handle = ctx
                .client
                .start_activity(Activities::heartbeat_until_canceled, (), options)
                .await?;

            // 2. Wait for a recorded heartbeat from the running activity.
            tokio::time::timeout(Duration::from_secs(30), async {
                loop {
                    let desc = handle.describe(ActivityDescribeOptions::default()).await?;
                    if desc.status() == ActivityExecutionStatus::Running
                        && desc.last_heartbeat_time().is_some()
                    {
                        return Ok::<_, anyhow::Error>(());
                    }
                    tokio::time::sleep(Duration::from_millis(100)).await;
                }
            })
            .await??;

            // 3. Cancel the activity through its handle.
            handle.cancel(ActivityCancelOptions::default()).await?;

            // 4. Assert the handle result fails with cancellation.
            let result = handle.result().await;
            ensure!(
                matches!(result, Err(ActivityResultError::Cancelled { .. })),
                "expected an activity cancellation error, got {result:?}"
            );

            // 5. Assert the terminal status is Canceled.
            let desc = handle.describe(ActivityDescribeOptions::default()).await?;
            ensure!(
                desc.status() == ActivityExecutionStatus::Canceled,
                "unexpected activity status: {:?}",
                desc.status()
            );
            Ok(FeatureOutcome::Passed)
        })
    }
}

pub fn feature() -> Box<dyn Feature> {
    Box::new(StandaloneActivityCancellation)
}
