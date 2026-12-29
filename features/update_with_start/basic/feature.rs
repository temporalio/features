use crate::harness::{Feature, FeatureContext, FeatureFuture, FeatureOutcome};
use anyhow::{Result, ensure};
use std::time::Duration;
use temporalio_client::{
    RpcOptions, WorkflowFetchHistoryOptions, WorkflowGetResultOptions, WorkflowIdConflictPolicy,
    WorkflowSignalOptions, WorkflowUpdateWithStartOptions,
    errors::{WorkflowStartError, WorkflowUpdateError, WorkflowUpdateWithStartError},
};
use temporalio_common::protos::temporal::api::enums::v1::EventType;
use temporalio_macros::{workflow, workflow_methods};
use temporalio_sdk::{
    SyncWorkflowContext, WorkerOptions, WorkflowContext, WorkflowContextView, WorkflowResult,
    workflow_replayer::WorkflowReplayerOptions,
};

#[workflow]
pub struct Workflow {
    state: String,
    counter: i64,
    finished: bool,
}

#[workflow_methods]
impl Workflow {
    #[init]
    pub fn new(_ctx: &WorkflowContextView, initial: String) -> Self {
        Self {
            state: initial,
            counter: 0,
            finished: false,
        }
    }

    #[run]
    pub async fn run(ctx: &mut WorkflowContext<Self>) -> WorkflowResult<String> {
        let _ = ctx.wait_condition(|w| w.finished).await;
        Ok(ctx.state(|w| format!("{}:{}", w.state, w.counter)))
    }

    #[update]
    pub async fn add(
        ctx: &mut WorkflowContext<Self>,
        delta: i64,
    ) -> Result<String, Box<dyn std::error::Error + Send + Sync>> {
        Ok(ctx.state_mut(|w| {
            w.counter += delta;
            format!("{}:{}", w.state, w.counter)
        }))
    }

    #[update_validator(add)]
    pub fn validate_add(
        &self,
        _ctx: &WorkflowContextView,
        delta: &i64,
    ) -> Result<(), Box<dyn std::error::Error + Send + Sync>> {
        if *delta < 0 {
            return Err(format!("delta must be non-negative: {delta}").into());
        }
        Ok(())
    }

    #[signal]
    pub fn finish(&mut self, _ctx: &mut SyncWorkflowContext<Self>) {
        self.finished = true;
    }
}

struct UpdateWithStartBasic;

impl Feature for UpdateWithStartBasic {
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
            let wf_id = format!("update-with-start-{}", ctx.task_queue);

            // 1. New run
            let handle1 = ctx
                .client
                .start_update_with_start_workflow(
                    Workflow::run,
                    "start-1".to_string(),
                    Workflow::add,
                    1,
                    WorkflowUpdateWithStartOptions::new(
                        ctx.task_queue.clone(),
                        wf_id.clone(),
                        WorkflowIdConflictPolicy::UseExisting,
                    )
                    .execution_timeout(Duration::from_secs(60))
                    .build(),
                )
                .await?;
            let res1 = handle1.get_result(RpcOptions::default()).await?;
            ensure!(res1 == "start-1:1", "expected 'start-1:1', got {res1:?}");
            ensure!(handle1.workflow_id() == wf_id);
            let run1_id = handle1
                .workflow_run_id()
                .ok_or_else(|| anyhow::anyhow!("expected workflow run ID on handle1"))?
                .to_string();
            ensure!(!run1_id.is_empty(), "expected non-empty run ID");

            // 2. USE_EXISTING attaches to existing run without applying replacement start input
            let handle2 = ctx
                .client
                .start_update_with_start_workflow(
                    Workflow::run,
                    "start-replacement".to_string(),
                    Workflow::add,
                    2,
                    WorkflowUpdateWithStartOptions::new(
                        ctx.task_queue.clone(),
                        wf_id.clone(),
                        WorkflowIdConflictPolicy::UseExisting,
                    )
                    .execution_timeout(Duration::from_secs(60))
                    .build(),
                )
                .await?;
            let res2 = handle2.get_result(RpcOptions::default()).await?;
            ensure!(res2 == "start-1:3", "expected 'start-1:3', got {res2:?}");
            ensure!(
                handle2.workflow_run_id() == Some(run1_id.as_str()),
                "expected same run ID {run1_id:?}, got {:?}",
                handle2.workflow_run_id()
            );

            // 3. FAIL fails on already-running workflow and leaves it untouched
            let fail_res = ctx
                .client
                .execute_update_with_start_workflow(
                    Workflow::run,
                    "start-fail".to_string(),
                    Workflow::add,
                    10,
                    WorkflowUpdateWithStartOptions::new(
                        ctx.task_queue.clone(),
                        wf_id.clone(),
                        WorkflowIdConflictPolicy::Fail,
                    )
                    .execution_timeout(Duration::from_secs(60))
                    .build(),
                )
                .await;
            ensure!(
                matches!(
                    fail_res,
                    Err(WorkflowUpdateWithStartError::Start(
                        WorkflowStartError::AlreadyStarted { .. }
                    ))
                ),
                "expected Start(AlreadyStarted), got {fail_res:?}"
            );

            // 4. Duplicate Update ID applies the state change only once
            let dedupe_update_id = "update-with-start-dedupe";
            for _ in 0..2 {
                let res_dedupe = ctx
                    .client
                    .execute_update_with_start_workflow(
                        Workflow::run,
                        "start-dedupe".to_string(),
                        Workflow::add,
                        5,
                        WorkflowUpdateWithStartOptions::new(
                            ctx.task_queue.clone(),
                            wf_id.clone(),
                            WorkflowIdConflictPolicy::UseExisting,
                        )
                        .execution_timeout(Duration::from_secs(60))
                        .update_id(dedupe_update_id.to_string())
                        .build(),
                    )
                    .await?;
                ensure!(
                    res_dedupe == "start-1:8",
                    "expected 'start-1:8', got {res_dedupe:?}"
                );
            }

            // 5. Validator rejection returns an error and records no WorkflowExecutionUpdateAccepted event
            let reject_wf_id = format!("{wf_id}-reject");
            let reject_res = ctx
                .client
                .execute_update_with_start_workflow(
                    Workflow::run,
                    "start-reject".to_string(),
                    Workflow::add,
                    -1,
                    WorkflowUpdateWithStartOptions::new(
                        ctx.task_queue.clone(),
                        reject_wf_id.clone(),
                        WorkflowIdConflictPolicy::Fail,
                    )
                    .execution_timeout(Duration::from_secs(60))
                    .build(),
                )
                .await;
            match reject_res {
                Err(WorkflowUpdateWithStartError::Update(WorkflowUpdateError::Failed(failure))) => {
                    ensure!(
                        failure.message.contains("delta must be non-negative"),
                        "expected validator failure message, got {:?}",
                        failure.message
                    );
                }
                other => anyhow::bail!("expected Update(Failed), got {other:?}"),
            }

            let reject_handle = ctx.client.get_workflow_handle::<Workflow>(&reject_wf_id);
            reject_handle
                .signal(Workflow::finish, (), WorkflowSignalOptions::default())
                .await?;
            let reject_wf_result = reject_handle
                .get_result(WorkflowGetResultOptions::default())
                .await?;
            ensure!(
                reject_wf_result == "start-reject:0",
                "expected 'start-reject:0', got {reject_wf_result:?}"
            );

            let reject_events = reject_handle
                .fetch_history(WorkflowFetchHistoryOptions::default())
                .into_events()
                .await?;
            for ev in &reject_events {
                ensure!(
                    ev.event_type() != EventType::WorkflowExecutionUpdateAccepted,
                    "expected no WorkflowExecutionUpdateAccepted event"
                );
                ensure!(
                    ev.event_type() != EventType::WorkflowExecutionUpdateRejected,
                    "expected no WorkflowExecutionUpdateRejected event"
                );
            }

            // Finish wf-1 and verify final state + history
            let wf1_handle = ctx.client.get_workflow_handle::<Workflow>(&wf_id);
            wf1_handle
                .signal(Workflow::finish, (), WorkflowSignalOptions::default())
                .await?;
            let final_result = wf1_handle
                .get_result(WorkflowGetResultOptions::default())
                .await?;
            ensure!(
                final_result == "start-1:8",
                "expected 'start-1:8', got {final_result:?}"
            );

            let wf1_events = wf1_handle
                .fetch_history(WorkflowFetchHistoryOptions::default())
                .into_events()
                .await?;
            let mut completed_updates = 0;
            for ev in &wf1_events {
                ensure!(
                    ev.event_type() != EventType::WorkflowExecutionUpdateRejected,
                    "expected no WorkflowExecutionUpdateRejected event"
                );
                if ev.event_type() == EventType::WorkflowExecutionUpdateCompleted {
                    completed_updates += 1;
                }
            }
            ensure!(
                completed_updates == 3,
                "expected 3 completed updates, got {completed_updates}"
            );

            Ok(FeatureOutcome::Passed)
        })
    }
}

pub fn feature() -> Box<dyn Feature> {
    Box::new(UpdateWithStartBasic)
}
