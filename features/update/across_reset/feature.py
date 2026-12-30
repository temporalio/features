import asyncio
import uuid
from collections.abc import Callable

from temporalio import workflow
from temporalio.api.common.v1 import WorkflowExecution
from temporalio.api.enums.v1 import (
    ResetReapplyExcludeType,
    UpdateAdmittedEventOrigin,
    WorkflowTaskFailedCause,
)
from temporalio.api.history.v1 import HistoryEvent
from temporalio.api.workflowservice.v1 import ResetWorkflowExecutionRequest
from temporalio.client import (
    WorkflowHandle,
    WorkflowUpdateFailedError,
    WorkflowUpdateStage,
)
from temporalio.exceptions import ApplicationError

from harness.python.feature import Runner, register_feature

UPDATE_ID = "test-update"
REJECTED_ID = "rejected-on-original"
FOLLOW_UP_ID = "follow-up"


@workflow.defn
class Workflow:
    def __init__(self) -> None:
        self.count = 0
        self.enabled = False
        self.released = False
        self.finished = False

    @workflow.run
    async def run(self) -> int:
        await workflow.wait_condition(lambda: self.finished)
        return self.count

    @workflow.signal
    def enable(self) -> None:
        self.enabled = True

    @workflow.query
    def is_enabled(self) -> bool:
        return self.enabled

    @workflow.signal
    def release(self) -> None:
        self.released = True

    @workflow.signal
    def finish(self) -> None:
        self.finished = True

    @workflow.update
    async def add(self, delta: int, blocked: bool) -> int:
        if blocked:
            await workflow.wait_condition(lambda: self.released)
        self.count += delta
        return self.count

    @add.validator
    def validate_add(self, delta: int, blocked: bool) -> None:
        if delta == 0 or (delta < 0 and not self.enabled):
            raise ApplicationError(
                "invalid delta", type="InvalidDelta", non_retryable=True
            )


async def check_result(runner: Runner, first: WorkflowHandle) -> None:
    # 1. Reapplied and accepted (delta 2)
    # 2. Reapplied and rejected (delta -2)
    # 3. Reset before Update completion (delta 3)
    for delta in (2, -2, 3):
        reject = delta < 0
        blocked = delta == 3
        started = (
            first if delta == 2 else await runner.start_single_parameterless_workflow()
        )
        original_id = started.first_execution_run_id
        assert original_id
        original = runner.client.get_workflow_handle(started.id, run_id=original_id)
        boundary = await wait_for_event(
            original, lambda e: e.HasField("workflow_task_completed_event_attributes")
        )
        # 2. Enable Update A on the original run.
        if reject:
            await original.signal(Workflow.enable)
            async with asyncio.timeout(10):
                while not await original.query(Workflow.is_enabled):
                    await asyncio.sleep(0.1)
        # 3. Wait for acceptance without completing the Update.
        if blocked:
            await original.start_update(
                Workflow.add,
                args=[delta, True],
                id=UPDATE_ID,
                wait_for_stage=WorkflowUpdateStage.ACCEPTED,
            )
        else:
            assert (
                await original.execute_update(
                    Workflow.add, args=[delta, False], id=UPDATE_ID
                )
                == delta
            )
        # 2. Verify that the original run rejects Update B.
        if reject:
            try:
                await original.execute_update(
                    Workflow.add, args=[0, False], id=REJECTED_ID
                )
            except WorkflowUpdateFailedError as err:
                assert isinstance(err.cause, ApplicationError)
                assert err.cause.type == "InvalidDelta"
            else:
                raise AssertionError("Expected the original Update to be rejected")
        await check_history(original, completed=not blocked, rejected=False)

        reset = await runner.client.workflow_service.reset_workflow_execution(
            ResetWorkflowExecutionRequest(
                namespace=runner.namespace,
                workflow_execution=WorkflowExecution(
                    workflow_id=original.id, run_id=original_id
                ),
                reason="verify Update reapplication",
                request_id=str(uuid.uuid4()),
                workflow_task_finish_event_id=boundary,
                # 2. Exclude the enable signal so the reset run rejects Update A.
                reset_reapply_exclude_types=(
                    [ResetReapplyExcludeType.RESET_REAPPLY_EXCLUDE_TYPE_SIGNAL]
                    if reject
                    else []
                ),
            )
        )
        assert reset.run_id and reset.run_id != original_id
        handle = runner.client.get_workflow_handle(started.id, run_id=reset.run_id)
        marker = (boundary, original_id, reset.run_id)
        follow_up = not reject and not blocked
        expected = 0 if reject else delta
        if not reject:
            await wait_for_event(
                handle,
                lambda e: (
                    e.workflow_execution_update_accepted_event_attributes.protocol_instance_id
                    == UPDATE_ID
                ),
            )
            # 3. Verify the Update is still pending before releasing it on the reset run.
            if blocked:
                await check_history(
                    handle, completed=False, rejected=False, marker=marker
                )
                await handle.signal(Workflow.release)
            assert await handle.get_update_handle(UPDATE_ID).result() == delta
        # 1. Send a fresh Update after the reapplied Update completes.
        if follow_up:
            expected += 5
            assert (
                await handle.execute_update(
                    Workflow.add, args=[5, False], id=FOLLOW_UP_ID
                )
                == expected
            )
        await handle.signal(Workflow.finish)
        assert await handle.result(follow_runs=False) == expected
        await check_history(
            handle,
            completed=not reject,
            rejected=reject,
            marker=marker,
            follow_up=follow_up,
        )


async def wait_for_event(
    handle: WorkflowHandle, predicate: Callable[[HistoryEvent], bool]
) -> int:
    async with asyncio.timeout(10):
        while True:
            async for event in handle.fetch_history_events():
                if predicate(event):
                    return event.event_id
            await asyncio.sleep(0.1)


async def check_history(
    handle: WorkflowHandle,
    *,
    completed: bool,
    rejected: bool,
    marker: tuple[int, str, str] | None = None,
    follow_up: bool = False,
) -> None:
    reset = admitted = accepted = completion = 0
    follow_up_accepted = follow_up_completed = 0
    async for event in handle.fetch_history_events():
        event_id = event.event_id
        if marker and event_id == marker[0]:
            failure = event.workflow_task_failed_event_attributes
            assert (
                failure.cause
                == WorkflowTaskFailedCause.WORKFLOW_TASK_FAILED_CAUSE_RESET_WORKFLOW
            )
            assert failure.base_run_id == marker[1]
            assert failure.new_run_id == marker[2]
            reset = event_id
        if event.HasField("workflow_execution_update_admitted_event_attributes"):
            admission = event.workflow_execution_update_admitted_event_attributes
            assert admission.request.meta.update_id == UPDATE_ID
            assert (
                admission.origin
                == UpdateAdmittedEventOrigin.UPDATE_ADMITTED_EVENT_ORIGIN_REAPPLY
            )
            assert admitted == 0
            admitted = event_id
        if event.HasField("workflow_execution_update_accepted_event_attributes"):
            update_id = event.workflow_execution_update_accepted_event_attributes.protocol_instance_id
            if update_id == FOLLOW_UP_ID:
                assert follow_up and follow_up_accepted == 0
                follow_up_accepted = event_id
                continue
            assert update_id == UPDATE_ID
            assert accepted == 0
            accepted = event_id
        if event.HasField("workflow_execution_update_completed_event_attributes"):
            accepted_id = event.workflow_execution_update_completed_event_attributes.accepted_event_id
            if follow_up_accepted and accepted_id == follow_up_accepted:
                assert follow_up_completed == 0
                follow_up_completed = event_id
                continue
            assert accepted_id == accepted
            assert completion == 0
            completion = event_id
        assert not event.HasField("workflow_execution_update_rejected_event_attributes")
    if marker:
        assert reset == marker[0] and admitted > reset, (
            "Expected reset marker and readmission"
        )
    else:
        assert admitted == 0, "Unexpected admission on original run"
    assert accepted == 0 if rejected else accepted > admitted, (
        "Unexpected acceptance history"
    )
    assert completion > accepted if completed else completion == 0, (
        "Unexpected completion history"
    )
    if follow_up:
        assert completion < follow_up_accepted < follow_up_completed


register_feature(workflows=[Workflow], check_result=check_result)
