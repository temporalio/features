use crate::harness::{Feature, FeatureContext, FeatureFuture, FeatureOutcome};
use anyhow::{Context, Result, ensure};
use std::time::Duration;
use temporalio_client::{
    Client, RpcOptions, WorkflowExecutionInfo, WorkflowGetResultOptions, WorkflowHandle,
    WorkflowStartOptions, WorkflowStartUpdateOptions, errors::WorkflowUpdateError,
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
            // 1. Reapplied and accepted (delta 2)
            // 2. Reapplied and rejected (delta -2)
            // 3. Reset before Update completion (delta 3)
            for (delta, reject, blocked) in [(2, false, false), (-2, true, false), (3, false, true)]
            {
                let workflow_id = format!("{}-{delta}", ctx.task_queue);
                let original = ctx
                    .client
                    .start_workflow(
                        Workflow::run,
                        (),
                        WorkflowStartOptions::new(ctx.task_queue.clone(), workflow_id.clone())
                            .execution_timeout(Duration::from_secs(60))
                            .build(),
                    )
                    .await?;
                let original_id = original
                    .info()
                    .first_execution_run_id
                    .as_deref()
                    .or_else(|| original.run_id())
                    .context("missing original run ID")?;
                let original = pinned_handle(ctx, &workflow_id, original_id);
                let boundary = wait_for_event(&original, |e| {
                    e.event_type() == EventType::WorkflowTaskCompleted
                })
                .await?;
                // 2. Enable Update A on the original run.
                if reject {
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
                }
                // 3. Start the blocked Update and leave it incomplete.
                let handle = original
                    .start_update(
                        Workflow::add,
                        (delta, blocked),
                        WorkflowStartUpdateOptions::builder()
                            .update_id(UPDATE.to_owned())
                            .build(),
                    )
                    .await?;
                if !blocked {
                    ensure!(handle.get_result(RpcOptions::default()).await? == delta);
                }
                // 2. Verify that the original run rejects Update B.
                if reject {
                    let outcome = original
                        .execute_update(
                            Workflow::add,
                            (0, false),
                            temporalio_client::WorkflowExecuteUpdateOptions::builder()
                                .update_id(REJECTED.to_owned())
                                .build(),
                        )
                        .await;
                    // Rust SDK 1.2.0 wraps validator errors in an untyped ApplicationFailure.
                    ensure!(
                        matches!(outcome, Err(WorkflowUpdateError::Failed(ref failure)) if failure.message == "invalid delta"),
                        "expected original validator failure, got {outcome:?}"
                    );
                }
                check_history(&original, None, !blocked, false, false).await?;

                let reset = ctx
                    .client
                    .connection()
                    .workflow_service()
                    .reset_workflow_execution(temporalio_client::tonic::Request::new(
                        ResetWorkflowExecutionRequest {
                            namespace: ctx.namespace.clone(),
                            workflow_execution: Some(WorkflowExecution {
                                workflow_id: workflow_id.clone(),
                                run_id: original_id.to_owned(),
                            }),
                            reason: "verify Update reapplication".to_owned(),
                            request_id: format!("reset-{workflow_id}"),
                            workflow_task_finish_event_id: boundary,
                            // 2. Exclude the enable signal so the reset run rejects Update A.
                            reset_reapply_exclude_types: if reject {
                                vec![ResetReapplyExcludeType::Signal.into()]
                            } else {
                                vec![]
                            },
                            ..Default::default()
                        },
                    ))
                    .await?
                    .into_inner();
                ensure!(!reset.run_id.is_empty() && reset.run_id != original_id);
                let reset = pinned_handle(ctx, &workflow_id, &reset.run_id);
                let follow_up = !reject && !blocked;
                let mut expected = if reject { 0 } else { delta };
                if !reject {
                    wait_for_event(&reset, |e| {
                        matches!(
                            &e.attributes,
                            Some(Attributes::WorkflowExecutionUpdateAcceptedEventAttributes(a))
                                if a.protocol_instance_id == UPDATE
                        )
                    })
                    .await?;
                    // 3. Verify the Update is still pending before releasing it on the reset run.
                    if blocked {
                        check_history(&reset, Some((boundary, original_id)), false, false, false)
                            .await?;
                        reset
                            .signal(Workflow::release, (), Default::default())
                            .await?;
                    }
                    ensure!(
                        reset
                            .get_update_handle(Workflow::add, UPDATE)
                            .get_result(RpcOptions::default())
                            .await?
                            == delta
                    );
                }
                // 1. Send a fresh Update after the reapplied Update completes.
                if follow_up {
                    expected += 5;
                    ensure!(
                        reset
                            .execute_update(
                                Workflow::add,
                                (5, false),
                                temporalio_client::WorkflowExecuteUpdateOptions::builder()
                                    .update_id(FOLLOW_UP.to_owned())
                                    .build(),
                            )
                            .await?
                            == expected
                    );
                }
                reset
                    .signal(Workflow::finish, (), Default::default())
                    .await?;
                ensure!(
                    reset
                        .get_result(
                            WorkflowGetResultOptions::builder()
                                .follow_runs(false)
                                .build()
                        )
                        .await?
                        == expected
                );
                check_history(
                    &reset,
                    Some((boundary, original_id)),
                    !reject,
                    reject,
                    follow_up,
                )
                .await?;
            }
            Ok(FeatureOutcome::Passed)
        })
    }
}

fn pinned_handle(
    ctx: &FeatureContext,
    workflow_id: &str,
    run_id: &str,
) -> WorkflowHandle<Client, Workflow> {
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
    handle: &WorkflowHandle<Client, Workflow>,
    predicate: impl Fn(&HistoryEvent) -> bool,
) -> Result<i64> {
    tokio::time::timeout(Duration::from_secs(30), async {
        loop {
            let events = handle
                .fetch_history(Default::default())
                .into_events()
                .await?;
            if let Some(event) = events.iter().find(|e| predicate(e)) {
                return Ok(event.event_id);
            }
            tokio::time::sleep(Duration::from_millis(100)).await;
        }
    })
    .await
    .context("expected history event was not recorded")?
}

async fn check_history(
    handle: &WorkflowHandle<Client, Workflow>,
    boundary: Option<(i64, &str)>,
    completed: bool,
    rejected: bool,
    follow_up: bool,
) -> Result<()> {
    let (mut reset, mut admitted, mut accepted, mut completion) = (0, 0, 0, 0);
    let (mut follow_up_accepted, mut follow_up_completed) = (0, 0);
    for event in handle
        .fetch_history(Default::default())
        .into_events()
        .await?
    {
        let id = event.event_id;
        if let Some((boundary_id, base_run_id)) = boundary
            && boundary_id == id
        {
            let Some(Attributes::WorkflowTaskFailedEventAttributes(failure)) = &event.attributes
            else {
                anyhow::bail!("reset boundary is not a WorkflowTaskFailed event");
            };
            ensure!(failure.cause == i32::from(WorkflowTaskFailedCause::ResetWorkflow));
            ensure!(failure.base_run_id == base_run_id);
            ensure!(Some(failure.new_run_id.as_str()) == handle.run_id());
            reset = id;
        }
        match event.attributes {
            Some(Attributes::WorkflowExecutionUpdateAdmittedEventAttributes(a)) => {
                ensure!(
                    a.request
                        .and_then(|r| r.meta)
                        .is_some_and(|m| m.update_id == UPDATE)
                );
                ensure!(a.origin == i32::from(UpdateAdmittedEventOrigin::Reapply) && admitted == 0);
                admitted = id;
            }
            Some(Attributes::WorkflowExecutionUpdateAcceptedEventAttributes(a)) => {
                if a.protocol_instance_id == FOLLOW_UP {
                    ensure!(follow_up && follow_up_accepted == 0);
                    follow_up_accepted = id;
                    continue;
                }
                ensure!(a.protocol_instance_id == UPDATE && accepted == 0);
                accepted = id;
            }
            Some(Attributes::WorkflowExecutionUpdateCompletedEventAttributes(a)) => {
                if follow_up_accepted != 0 && a.accepted_event_id == follow_up_accepted {
                    ensure!(follow_up_completed == 0);
                    follow_up_completed = id;
                    continue;
                }
                ensure!(a.accepted_event_id == accepted && completion == 0);
                completion = id;
            }
            _ => ensure!(event.event_type() != EventType::WorkflowExecutionUpdateRejected),
        }
    }
    if let Some((id, _)) = boundary {
        ensure!(
            reset == id && admitted > reset,
            "expected reset marker and readmission"
        );
    } else {
        ensure!(admitted == 0, "unexpected admission on original run");
    }
    ensure!(
        if rejected {
            accepted == 0
        } else {
            accepted > admitted
        },
        "unexpected acceptance history"
    );
    ensure!(
        if completed {
            completion > accepted
        } else {
            completion == 0
        },
        "unexpected completion history"
    );
    if follow_up {
        ensure!(completion < follow_up_accepted && follow_up_accepted < follow_up_completed);
    }
    Ok(())
}

pub fn feature() -> Box<dyn Feature> {
    Box::new(AcrossReset)
}
