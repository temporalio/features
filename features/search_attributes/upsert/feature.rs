use crate::harness::{Feature, FeatureContext, FeatureFuture, FeatureOutcome};
use crate::search_attributes::{
    KEYWORD, NUMBER, check_history_values, check_stage, check_started, matches_values,
    start_options,
};
use anyhow::{Result, anyhow, ensure};
use temporalio_client::{WorkflowExecuteUpdateOptions, WorkflowGetResultOptions};
use temporalio_common::error::ApplicationFailure;
use temporalio_common::{
    protos::temporal::api::history::v1::history_event::Attributes,
    search_attributes::SearchAttributes,
};
use temporalio_macros::{workflow, workflow_methods};
use temporalio_sdk::{
    SyncWorkflowContext, WorkerOptions, WorkflowContext, WorkflowResult,
    workflow_replayer::WorkflowReplayerOptions,
};

#[workflow]
#[derive(Default)]
pub struct UpsertWorkflow {
    finished: bool,
}

#[workflow_methods]
impl UpsertWorkflow {
    #[run]
    pub async fn run(ctx: &mut WorkflowContext<Self>) -> WorkflowResult<()> {
        if !matches_values(&ctx.search_attributes(), Some(("old", 1))) {
            return Err(ApplicationFailure::non_retryable(
                "Unexpected initial typed workflow search attributes",
            )
            .into());
        }
        // Keep the run open so the close record cannot mask an unindexed unset.
        ctx.wait_condition(|state| state.finished).await?;
        Ok(())
    }

    #[update]
    pub fn change(&mut self, ctx: &mut SyncWorkflowContext<Self>, unset: bool) -> bool {
        if unset {
            // 2. Unset
            ctx.upsert_search_attributes([KEYWORD.value_unset(), NUMBER.value_unset()]);
            matches_values(&ctx.search_attributes(), None)
        } else {
            // 1. Overwrite
            ctx.upsert_search_attributes([KEYWORD.value_set("new".into())]);
            matches_values(&ctx.search_attributes(), Some(("new", 1)))
        }
    }

    #[signal]
    pub fn finish(&mut self, _ctx: &mut SyncWorkflowContext<Self>) {
        self.finished = true;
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
                .register_workflow::<UpsertWorkflow>()?
                .build(),
        ))
    }

    fn replay_options(&self, ctx: &FeatureContext) -> Result<Option<WorkflowReplayerOptions>> {
        Ok(Some(ctx.replay_options::<UpsertWorkflow>()?))
    }

    fn execute<'a>(&'a self, ctx: &'a FeatureContext) -> FeatureFuture<'a> {
        Box::pin(async move {
            let handle = ctx
                .client
                .start_workflow(UpsertWorkflow::run, (), start_options(ctx))
                .await?;
            check_stage(&ctx.client, &handle, Some(("old", 1))).await?;
            // 1. Overwrite; 2. Unset while running
            for unset in [false, true] {
                ensure!(
                    handle
                        .execute_update(
                            UpsertWorkflow::change,
                            unset,
                            WorkflowExecuteUpdateOptions::default()
                        )
                        .await?,
                    "Unexpected typed workflow search attributes after update (unset={unset})"
                );
                check_stage(&ctx.client, &handle, (!unset).then_some(("new", 1))).await?;
            }
            // Signal only after Visibility shows both keys unset on the running execution.
            handle
                .signal(UpsertWorkflow::finish, (), Default::default())
                .await?;
            handle
                .get_result(WorkflowGetResultOptions::default())
                .await?;
            // 3. History
            let events = handle
                .fetch_history(Default::default())
                .into_events()
                .await?;
            check_started(&events)?;
            let updates = events
                .iter()
                .filter_map(|event| {
                    if let Some(Attributes::UpsertWorkflowSearchAttributesEventAttributes(attrs)) =
                        &event.attributes
                    {
                        Some(attrs.search_attributes.as_ref())
                    } else {
                        None
                    }
                })
                .collect::<Vec<_>>();
            ensure!(
                updates.len() == 2,
                "Expected two upsert events, got {}",
                updates.len()
            );
            let overwrite =
                updates[0].ok_or_else(|| anyhow!("Missing overwrite history attributes"))?;
            ensure!(
                !overwrite.indexed_fields.contains_key(NUMBER.name())
                    && SearchAttributes::from_proto(overwrite)
                        .get(&KEYWORD)
                        .as_deref()
                        == Some("new"),
                "Expected only the new Keyword in the overwrite history event"
            );
            check_history_values(updates[1], None)?;
            Ok(FeatureOutcome::Passed)
        })
    }
}
