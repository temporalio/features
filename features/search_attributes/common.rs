use crate::harness::FeatureContext;
use anyhow::{Result, anyhow, ensure};
use futures::TryStreamExt;
use std::time::Duration;
use temporalio_client::{Client, WorkflowHandle, WorkflowStartOptions};
use temporalio_common::{
    HasWorkflowDefinition,
    protos::temporal::api::{
        common::v1::SearchAttributes as ProtoSearchAttributes,
        history::v1::{HistoryEvent, history_event::Attributes},
    },
    search_attributes::{SearchAttributeKey, SearchAttributes},
};

pub(crate) const KEYWORD: SearchAttributeKey<String> =
    SearchAttributeKey::keyword("FeaturesKeyword");
pub(crate) const NUMBER: SearchAttributeKey<i64> = SearchAttributeKey::int("FeaturesInt");

pub(crate) fn matches_values(attrs: &SearchAttributes, expected: Option<(&str, i64)>) -> bool {
    let keyword = attrs.get(&KEYWORD);
    let number = attrs.get(&NUMBER);
    match expected {
        Some((text, int)) => keyword.as_deref() == Some(text) && number == Some(int),
        None => keyword.is_none() && number.is_none(),
    }
}

pub(crate) fn start_options(ctx: &FeatureContext) -> WorkflowStartOptions {
    let mut options = ctx.start_options();
    options.search_attributes = Some(SearchAttributes::new([
        KEYWORD.value_set("old".into()),
        NUMBER.value_set(1),
    ]));
    options
}

pub(crate) fn check_started(events: &[HistoryEvent]) -> Result<()> {
    let Some(Attributes::WorkflowExecutionStartedEventAttributes(started)) =
        events.first().and_then(|event| event.attributes.as_ref())
    else {
        anyhow::bail!("Missing workflow start event");
    };
    check_history_values(started.search_attributes.as_ref(), Some(("old", 1)))
}

pub(crate) async fn check_stage<W: HasWorkflowDefinition>(
    client: &Client,
    handle: &WorkflowHandle<Client, W>,
    expected: Option<(&str, i64)>,
) -> Result<()> {
    let desc = handle.describe(Default::default()).await?;
    ensure!(
        matches_values(&desc.search_attributes(), expected),
        "Unexpected Describe search attributes"
    );
    let predicate = match expected {
        Some((keyword, number)) => {
            format!("FeaturesKeyword = '{keyword}' AND FeaturesInt = {number}")
        }
        None => "FeaturesKeyword IS NULL AND FeaturesInt IS NULL AND ExecutionStatus = 'Running'"
            .to_owned(),
    };
    let query = format!("WorkflowId = '{}' AND {predicate}", desc.id());
    tokio::time::timeout(Duration::from_secs(10), async {
        loop {
            let results = client.list_workflows(&query, Default::default());
            futures::pin_mut!(results);
            while let Some(item) = results.try_next().await? {
                if item.run_id() == desc.run_id() {
                    return Ok::<_, anyhow::Error>(());
                }
            }
            tokio::time::sleep(Duration::from_millis(100)).await;
        }
    })
    .await
    .map_err(|_| anyhow!("Visibility did not find the run: {query}"))??;
    Ok(())
}

pub(crate) fn check_history_values(
    attrs: Option<&ProtoSearchAttributes>,
    expected: Option<(&str, i64)>,
) -> Result<()> {
    let attrs = attrs.ok_or_else(|| anyhow!("Missing search attributes in history"))?;
    for key in ["FeaturesKeyword", "FeaturesInt"] {
        let payload = attrs
            .indexed_fields
            .get(key)
            .ok_or_else(|| anyhow!("Missing history payload for {key}"))?;
        if expected.is_none() {
            let encoding = payload.metadata.get("encoding").map(Vec::as_slice);
            ensure!(
                encoding == Some(b"binary/null")
                    || (encoding == Some(b"json/plain") && payload.data == b"null"),
                "Expected unset payload for {key}, got {payload:?}"
            );
        }
    }
    ensure!(
        matches_values(&SearchAttributes::from_proto(attrs), expected),
        "Unexpected history search attributes"
    );
    Ok(())
}
