use crate::harness::{Feature, FeatureContext, FeatureFuture, FeatureOutcome};
use anyhow::{Context, Result, ensure};
use std::time::Duration;
use temporalio_client::grpc::WorkflowService;
use temporalio_client::tonic::IntoRequest;
use temporalio_common::protos::temporal::api::workflowservice::v1::{
    DescribeWorkerRequest, ListWorkersRequest,
};
use temporalio_macros::{workflow, workflow_methods};
use temporalio_sdk::{WorkerOptions, WorkflowContext, WorkflowResult, runtime::RuntimeOptions};

#[workflow]
#[derive(Default)]
pub struct Workflow;

#[workflow_methods]
impl Workflow {
    #[run]
    pub async fn run(_ctx: &mut WorkflowContext<Self>) -> WorkflowResult<()> {
        Ok(())
    }
}

struct Heartbeating;

impl Feature for Heartbeating {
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
                .build(),
        ))
    }

    #[allow(deprecated)]
    fn execute<'a>(&'a self, ctx: &'a FeatureContext) -> FeatureFuture<'a> {
        Box::pin(async move {
            let mut client = ctx.client.clone();
            let list = ListWorkersRequest {
                namespace: ctx.namespace.clone(),
                query: format!("TaskQueue=\"{}\"", ctx.task_queue),
                ..Default::default()
            };
            let mut instance_key = None;
            let mut first_heartbeat = None;
            let mut poll = tokio::time::interval(Duration::from_millis(250));
            tokio::time::timeout(Duration::from_secs(30), async {
                loop {
                    poll.tick().await;
                    // 1. List workers
                    if instance_key.is_none() {
                        let response = client
                            .list_workers(list.clone().into_request())
                            .await?
                            .into_inner();
                        if let Some(heartbeat) = response
                            .workers_info
                            .into_iter()
                            .filter_map(|info| info.worker_heartbeat)
                            .find(|heartbeat| heartbeat.task_queue == ctx.task_queue)
                        {
                            ensure!(
                                !heartbeat.worker_instance_key.is_empty(),
                                "listed worker has no instance key"
                            );
                            instance_key = Some(heartbeat.worker_instance_key);
                        }
                    }
                    // 2. Describe the worker
                    if let Some(key) = &instance_key {
                        let response = client
                            .describe_worker(
                                DescribeWorkerRequest {
                                    namespace: ctx.namespace.clone(),
                                    worker_instance_key: key.clone(),
                                }
                                .into_request(),
                            )
                            .await?
                            .into_inner();
                        let heartbeat = response
                            .worker_info
                            .and_then(|info| info.worker_heartbeat)
                            .context("described worker has no heartbeat")?;
                        ensure!(
                            heartbeat.worker_instance_key == *key
                                && heartbeat.task_queue == ctx.task_queue,
                            "described worker does not match instance {key} and queue {}",
                            ctx.task_queue
                        );
                        let timestamp = heartbeat
                            .heartbeat_time
                            .context("described worker has no heartbeat timestamp")?;
                        let time = (timestamp.seconds, timestamp.nanos);
                        // 3. Recurring heartbeat
                        if let Some(first) = first_heartbeat {
                            if time > first {
                                return Ok(FeatureOutcome::Passed);
                            }
                        } else {
                            first_heartbeat = Some(time);
                        }
                    }
                }
            })
            .await
            .with_context(|| {
                format!(
                    "timed out waiting for recurring heartbeat on {} (instance {instance_key:?})",
                    ctx.task_queue
                )
            })?
        })
    }
}

pub fn feature() -> Box<dyn Feature> {
    Box::new(Heartbeating)
}
