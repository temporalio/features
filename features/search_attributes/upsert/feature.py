from temporalio import workflow
from temporalio.client import WorkflowHandle

from features.search_attributes.common import (
    KEYWORD,
    NUMBER,
    check_stage,
    check_started,
    check_workflow_values,
    history_values,
    start,
)
from harness.python.feature import Runner, register_feature


@workflow.defn
class UpsertWorkflow:
    def __init__(self) -> None:
        self._finished = False

    @workflow.run
    async def run(self) -> None:
        check_workflow_values(("old", 1))
        # Keep the run open so the close record cannot mask an unindexed unset.
        await workflow.wait_condition(lambda: self._finished)

    @workflow.update
    def change(self, unset: bool) -> None:
        if unset:
            # 2. Unset
            workflow.upsert_search_attributes(
                [KEYWORD.value_unset(), NUMBER.value_unset()]
            )
            check_workflow_values((None, None))
        else:
            # 1. Overwrite
            workflow.upsert_search_attributes([KEYWORD.value_set("new")])
            check_workflow_values(("new", 1))

    @workflow.signal
    def finish(self) -> None:
        self._finished = True


async def start_workflow(runner: Runner) -> WorkflowHandle:
    return await start(runner, UpsertWorkflow.run)


async def check_result(runner: Runner, handle: WorkflowHandle) -> None:
    await check_stage(runner, handle, ("old", 1))
    # 1. Overwrite
    await handle.execute_update(UpsertWorkflow.change, False)
    await check_stage(runner, handle, ("new", 1))
    # 2. Unset while running
    await handle.execute_update(UpsertWorkflow.change, True)
    await check_stage(runner, handle, (None, None))
    # Signal only after Visibility shows both keys unset on the running execution.
    await handle.signal(UpsertWorkflow.finish)
    await handle.result()
    # 3. History
    events = (await handle.fetch_history()).events
    await check_started(
        events[0].workflow_execution_started_event_attributes.search_attributes
    )
    updates = [
        event.upsert_workflow_search_attributes_event_attributes.search_attributes
        for event in events
        if event.HasField("upsert_workflow_search_attributes_event_attributes")
    ]
    assert len(updates) == 2
    assert await history_values(updates[0], keyword_only=True) == ("new",)
    assert await history_values(updates[1]) == (None, None)


register_feature(
    workflows=[UpsertWorkflow], start=start_workflow, check_result=check_result
)
