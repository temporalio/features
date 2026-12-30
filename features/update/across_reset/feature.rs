use crate::harness::{Feature, FeatureContext, FeatureFuture, FeatureOutcome};
use anyhow::{Context, Result, ensure};
use std::collections::HashMap;
use std::time::Duration;
use temporalio_client::{
    Client, RpcOptions, WorkflowExecuteUpdateOptions, WorkflowExecutionInfo,
    WorkflowGetResultOptions, WorkflowHandle, WorkflowStartOptions, WorkflowStartUpdateOptions,
    errors::WorkflowUpdateError,
};
use temporalio_common::protos::temporal::api::{
    common::v1::WorkflowExecution,
    enums::v1::{
        EventType, ResetReapplyExcludeType, UpdateAdmittedEventOrigin, WorkflowTaskFailedCause,
    },
    history::v1::{HistoryEvent, history_event::Attributes},
    workflowservice::v1::ResetWorkflowExecutionRequest,
};
use temporalio_macros::{workflow, workflow_methods};
use temporalio_sdk::{
    SyncWorkflowContext, WorkerOptions, WorkflowContext, WorkflowContextView, WorkflowResult,
    workflow_replayer::WorkflowReplayerOptions,
};

const UPDATE: &str = "test-update";
const REJECTED: &str = "rejected-on-original";
const FOLLOW_UP: &str = "follow-up";

#[workflow]
#[derive(Default)]
pub struct Workflow {
    count: i32,
    enabled: bool,
    released: bool,
    finished: bool,
}

#[workflow_methods]
impl Workflow {
    #[run]
    pub async fn run(ctx: &mut WorkflowContext<Self>) -> WorkflowResult<i32> {
        ctx.wait_condition(|w| w.finished).await?;
        Ok(ctx.state(|w| w.count))
    }

    #[signal]
    pub fn enable(&mut self, _ctx: &mut SyncWorkflowContext<Self>) {
        self.enabled = true;
    }

    #[query]
    pub fn enabled(&self, _ctx: &WorkflowContextView) -> bool {
        self.enabled
    }

    #[signal]
    pub fn release(&mut self, _ctx: &mut SyncWorkflowContext<Self>) {
        self.released = true;
    }

    #[signal]
    pub fn finish(&mut self, _ctx: &mut SyncWorkflowContext<Self>) {
        self.finished = true;
    }

    #[update]
    pub async fn add(
        ctx: &mut WorkflowContext<Self>,
        (delta, blocked): (i32, bool),
    ) -> Result<i32, Box<dyn std::error::Error + Send + Sync>> {
        if blocked {
            ctx.wait_condition(|w| w.released).await?;
        }
        Ok(ctx.state_mut(|w| {
            w.count += delta;
            w.count
        }))
    }

    #[update_validator(add)]
    pub fn validate_add(
        &self,
        _ctx: &WorkflowContextView,
        input: &(i32, bool),
    ) -> Result<(), Box<dyn std::error::Error + Send + Sync>> {
        let delta = input.0;
        if delta == 0 || (delta < 0 && !self.enabled) {
            return Err("invalid delta".into());
        }
        Ok(())
    }
}

struct AcrossReset;

impl Feature for AcrossReset {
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
            reapplied_and_accepted(ctx).await?;
            reapplied_and_rejected(ctx).await?;
            reset_before_completion(ctx).await?;
            Ok(FeatureOutcome::Passed)
        })
    }
}

type Run = WorkflowHandle<Client, Workflow>;

async fn reapplied_and_accepted(ctx: &FeatureContext) -> Result<()> {
    let (original, boundary) = start_run(ctx, "accepted").await?;
    ensure!(update_result(&original, UPDATE, 2).await? == 2);

    // Reset to before the original Update, then wait for it without resending it.
    let reset = reset_run(ctx, &original, boundary, &[]).await?;
    wait_for_acceptance(&reset).await?;
    ensure!(reapplied_result(&reset).await? == 2);
    ensure!(update_result(&reset, FOLLOW_UP, 5).await? == 7);
    ensure!(finish_run(&reset).await? == 7);

    // History distinguishes the reapplied Update from the fresh one and proves their order.
    let updates = read_updates(&reset).await?;
    ensure!(updates.len() == 2);
    let reapplied = updates.get(UPDATE).context("missing reapplied Update")?;
    let fresh = updates.get(FOLLOW_UP).context("missing fresh Update")?;
    ensure!(boundary < reapplied.admitted && reapplied.admitted < reapplied.accepted);
    ensure!(reapplied.accepted < reapplied.completed);
    ensure!(fresh.admitted == 0);
    ensure!(reapplied.completed < fresh.accepted && fresh.accepted < fresh.completed);
    Ok(())
}

async fn reapplied_and_rejected(ctx: &FeatureContext) -> Result<()> {
    // On the original run, the signal allows Update A to complete but does not allow Update B.
    let (original, boundary) = start_run(ctx, "rejected").await?;
    original
        .signal(Workflow::enable, (), Default::default())
        .await?;
    tokio::time::timeout(Duration::from_secs(30), async {
        while !original
            .query(Workflow::enabled, (), Default::default())
            .await?
        {
            tokio::time::sleep(Duration::from_millis(100)).await;
        }
        Ok::<_, anyhow::Error>(())
    })
    .await??;
    ensure!(update_result(&original, UPDATE, -2).await? == -2);
    let outcome = original
        .execute_update(
            Workflow::add,
            (0, false),
            WorkflowExecuteUpdateOptions::builder()
                .update_id(REJECTED.to_owned())
                .build(),
        )
        .await;
    // Rust SDK 1.2.0 wraps validator errors in an untyped ApplicationFailure.
    ensure!(
        matches!(outcome, Err(WorkflowUpdateError::Failed(ref failure)) if failure.message == "invalid delta"),
        "expected original validator failure, got {outcome:?}"
    );
    let updates = read_updates(&original).await?;
    ensure!(updates.len() == 1 && !updates.contains_key(REJECTED));
    let update_a = updates.get(UPDATE).context("missing Update A")?;
    ensure!(update_a.admitted == 0);
    ensure!(boundary < update_a.accepted && update_a.accepted < update_a.completed);

    // Exclude the signal from reapplication so Update A is invalid on the reset run.
    let reset = reset_run(ctx, &original, boundary, &[ResetReapplyExcludeType::Signal]).await?;
    ensure!(finish_run(&reset).await? == 0);

    // Check the closed run: A was readmitted but never accepted or completed, and B is absent.
    let updates = read_updates(&reset).await?;
    ensure!(updates.len() == 1 && !updates.contains_key(REJECTED));
    let reapplied = updates.get(UPDATE).context("missing reapplied Update A")?;
    ensure!(reapplied.admitted > boundary);
    ensure!(reapplied.accepted == 0 && reapplied.completed == 0);
    Ok(())
}

async fn reset_before_completion(ctx: &FeatureContext) -> Result<()> {
    // Leave the Update accepted but incomplete on the original run.
    let (original, boundary) = start_run(ctx, "in-flight").await?;
    original
        .start_update(
            Workflow::add,
            (3, true),
            WorkflowStartUpdateOptions::builder()
                .update_id(UPDATE.to_owned())
                .build(),
        )
        .await?;
    let updates = read_updates(&original).await?;
    ensure!(updates.len() == 1);
    let in_flight = updates.get(UPDATE).context("missing original Update")?;
    ensure!(in_flight.admitted == 0 && in_flight.accepted > boundary && in_flight.completed == 0);

    // The same Update must still be incomplete after acceptance on the reset run.
    let reset = reset_run(ctx, &original, boundary, &[]).await?;
    wait_for_acceptance(&reset).await?;
    let updates = read_updates(&reset).await?;
    let reapplied = updates.get(UPDATE).context("missing reapplied Update")?;
    ensure!(boundary < reapplied.admitted && reapplied.admitted < reapplied.accepted);
    ensure!(reapplied.completed == 0);

    // Release only the reset run and verify that the Update changes state once.
    reset
        .signal(Workflow::release, (), Default::default())
        .await?;
    ensure!(reapplied_result(&reset).await? == 3);
    ensure!(finish_run(&reset).await? == 3);
    let updates = read_updates(&reset).await?;
    ensure!(updates.len() == 1);
    let completed = updates.get(UPDATE).context("missing completed Update")?;
    ensure!(completed.completed > reapplied.accepted);
    Ok(())
}

async fn start_run(ctx: &FeatureContext, scenario: &str) -> Result<(Run, i64)> {
    let workflow_id = format!("{}-{scenario}", ctx.task_queue);
    let started = ctx
        .client
        .start_workflow(
            Workflow::run,
            (),
            WorkflowStartOptions::new(ctx.task_queue.clone(), workflow_id.clone())
                .execution_timeout(Duration::from_secs(60))
                .build(),
        )
        .await?;
    let original_id = started
        .info()
        .first_execution_run_id
        .as_deref()
        .or_else(|| started.run_id())
        .context("missing original run ID")?;
    let original = pinned_handle(ctx, &workflow_id, original_id);
    let initial = wait_for_event(&original, |e| {
        e.event_type() == EventType::WorkflowTaskCompleted
    })
    .await?;
    Ok((original, initial.event_id))
}

async fn reset_run(
    ctx: &FeatureContext,
    original: &Run,
    boundary: i64,
    excludes: &[ResetReapplyExcludeType],
) -> Result<Run> {
    let workflow_id = &original.info().workflow_id;
    let original_id = original.run_id().context("missing original run ID")?;
    let reset = ctx
        .client
        .connection()
        .workflow_service()
        .reset_workflow_execution(temporalio_client::tonic::Request::new(
            ResetWorkflowExecutionRequest {
                namespace: ctx.namespace.clone(),
                workflow_execution: Some(WorkflowExecution {
                    workflow_id: workflow_id.to_owned(),
                    run_id: original_id.to_owned(),
                }),
                reason: "verify Update reapplication".to_owned(),
                request_id: format!("reset-{workflow_id}"),
                workflow_task_finish_event_id: boundary,
                reset_reapply_exclude_types: excludes.iter().copied().map(i32::from).collect(),
                ..Default::default()
            },
        ))
        .await?
        .into_inner();
    ensure!(!reset.run_id.is_empty() && reset.run_id != original_id);
    let run = pinned_handle(ctx, workflow_id, &reset.run_id);
    let marker = wait_for_event(&run, |e| e.event_id == boundary).await?;
    let Some(Attributes::WorkflowTaskFailedEventAttributes(failure)) = marker.attributes else {
        anyhow::bail!("reset boundary is not a WorkflowTaskFailed event");
    };
    ensure!(failure.cause == i32::from(WorkflowTaskFailedCause::ResetWorkflow));
    ensure!(failure.base_run_id == original_id);
    ensure!(failure.new_run_id == reset.run_id);
    Ok(run)
}

async fn update_result(run: &Run, id: &str, delta: i32) -> Result<i32> {
    Ok(run
        .execute_update(
            Workflow::add,
            (delta, false),
            WorkflowExecuteUpdateOptions::builder()
                .update_id(id.to_owned())
                .build(),
        )
        .await?)
}

async fn reapplied_result(run: &Run) -> Result<i32> {
    Ok(run
        .get_update_handle(Workflow::add, UPDATE)
        .get_result(RpcOptions::default())
        .await?)
}

async fn finish_run(run: &Run) -> Result<i32> {
    run.signal(Workflow::finish, (), Default::default()).await?;
    Ok(run
        .get_result(
            WorkflowGetResultOptions::builder()
                .follow_runs(false)
                .build(),
        )
        .await?)
}

async fn wait_for_acceptance(run: &Run) -> Result<()> {
    wait_for_event(run, |e| {
        matches!(&e.attributes,
            Some(Attributes::WorkflowExecutionUpdateAcceptedEventAttributes(a)) if a.protocol_instance_id == UPDATE)
    }).await?;
    Ok(())
}

fn pinned_handle(ctx: &FeatureContext, workflow_id: &str, run_id: &str) -> Run {
    WorkflowHandle::new(
        ctx.client.clone(),
        WorkflowExecutionInfo::builder()
            .namespace(ctx.namespace.clone())
            .workflow_id(workflow_id)
            .run_id(run_id)
            .build(),
    )
}

async fn wait_for_event(
    handle: &Run,
    predicate: impl Fn(&HistoryEvent) -> bool,
) -> Result<HistoryEvent> {
    tokio::time::timeout(Duration::from_secs(30), async {
        loop {
            let events = handle
                .fetch_history(Default::default())
                .into_events()
                .await?;
            if let Some(event) = events.into_iter().find(|e| predicate(e)) {
                return Ok(event);
            }
            tokio::time::sleep(Duration::from_millis(100)).await;
        }
    })
    .await
    .context("expected history event was not recorded")?
}

#[derive(Default)]
struct UpdateEvents {
    admitted: i64,
    accepted: i64,
    completed: i64,
}

async fn read_updates(run: &Run) -> Result<HashMap<String, UpdateEvents>> {
    let mut updates = HashMap::<String, UpdateEvents>::new();
    let mut accepted = HashMap::new();
    for event in run.fetch_history(Default::default()).into_events().await? {
        let id = event.event_id;
        match event.attributes {
            Some(Attributes::WorkflowExecutionUpdateAdmittedEventAttributes(a)) => {
                ensure!(a.origin == i32::from(UpdateAdmittedEventOrigin::Reapply));
                let meta = a
                    .request
                    .and_then(|r| r.meta)
                    .context("missing Update metadata")?;
                let events = updates.entry(meta.update_id).or_default();
                ensure!(events.admitted == 0);
                events.admitted = id;
            }
            Some(Attributes::WorkflowExecutionUpdateAcceptedEventAttributes(a)) => {
                let events = updates.entry(a.protocol_instance_id.clone()).or_default();
                ensure!(events.accepted == 0);
                events.accepted = id;
                accepted.insert(id, a.protocol_instance_id);
            }
            Some(Attributes::WorkflowExecutionUpdateCompletedEventAttributes(a)) => {
                let key = accepted
                    .get(&a.accepted_event_id)
                    .context("missing Update acceptance")?;
                let events = updates.get_mut(key).context("missing accepted Update")?;
                ensure!(events.completed == 0);
                events.completed = id;
            }
            _ => ensure!(event.event_type() != EventType::WorkflowExecutionUpdateRejected),
        }
    }
    Ok(updates)
}

pub fn feature() -> Box<dyn Feature> {
    Box::new(AcrossReset)
}
