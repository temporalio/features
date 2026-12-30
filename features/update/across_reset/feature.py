import asyncio
import uuid
from collections.abc import Callable
from dataclasses import dataclass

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
    await reapplied_and_accepted(runner, first)
    await reapplied_and_rejected(runner)
    await reset_before_completion(runner)


async def reapplied_and_accepted(runner: Runner, first: WorkflowHandle) -> None:
    original, boundary = await start_run(runner, first)
    assert (
        await original.execute_update(Workflow.add, args=[2, False], id=UPDATE_ID) == 2
    )

    # Reset to before the original Update, then wait for it without resending it.
    reset = await reset_run(runner, original, boundary)
    await wait_for_acceptance(reset)
    assert await reset.get_update_handle(UPDATE_ID).result() == 2
    assert (
        await reset.execute_update(Workflow.add, args=[5, False], id=FOLLOW_UP_ID) == 7
    )
    assert await finish_run(reset) == 7

    # History distinguishes the reapplied Update from the fresh one and proves their order.
    updates = await read_updates(reset)
    assert updates.keys() == {UPDATE_ID, FOLLOW_UP_ID}
    reapplied, fresh = updates[UPDATE_ID], updates[FOLLOW_UP_ID]
    assert boundary < reapplied.admitted < reapplied.accepted < reapplied.completed
    assert fresh.admitted == 0
    assert reapplied.completed < fresh.accepted < fresh.completed


async def reapplied_and_rejected(runner: Runner) -> None:
    # On the original run, the signal allows Update A to complete but does not allow Update B.
    original, boundary = await start_run(runner)
    await original.signal(Workflow.enable)
    async with asyncio.timeout(30):
        while not await original.query(Workflow.is_enabled):
            await asyncio.sleep(0.1)
    assert (
        await original.execute_update(Workflow.add, args=[-2, False], id=UPDATE_ID)
        == -2
    )
    try:
        await original.execute_update(Workflow.add, args=[0, False], id=REJECTED_ID)
    except WorkflowUpdateFailedError as err:
        assert isinstance(err.cause, ApplicationError)
        assert err.cause.type == "InvalidDelta"
    else:
        raise AssertionError("Expected the original Update to be rejected")
    updates = await read_updates(original)
    assert updates.keys() == {UPDATE_ID}
    update_a = updates[UPDATE_ID]
    assert update_a.admitted == 0
    assert boundary < update_a.accepted < update_a.completed

    # Exclude the signal from reapplication so Update A is invalid on the reset run.
    reset = await reset_run(
        runner,
        original,
        boundary,
        ResetReapplyExcludeType.RESET_REAPPLY_EXCLUDE_TYPE_SIGNAL,
    )
    assert await finish_run(reset) == 0

    # Check the closed run: A was readmitted but never accepted or completed, and B is absent.
    updates = await read_updates(reset)
    assert updates.keys() == {UPDATE_ID}
    reapplied = updates[UPDATE_ID]
    assert reapplied.admitted > boundary
    assert reapplied.accepted == reapplied.completed == 0


async def reset_before_completion(runner: Runner) -> None:
    # Leave the Update accepted but incomplete on the original run.
    original, boundary = await start_run(runner)
    await original.start_update(
        Workflow.add,
        args=[3, True],
        id=UPDATE_ID,
        wait_for_stage=WorkflowUpdateStage.ACCEPTED,
    )
    updates = await read_updates(original)
    assert updates.keys() == {UPDATE_ID}
    in_flight = updates[UPDATE_ID]
    assert in_flight.admitted == in_flight.completed == 0
    assert in_flight.accepted > boundary

    # The same Update must still be incomplete after acceptance on the reset run.
    reset = await reset_run(runner, original, boundary)
    await wait_for_acceptance(reset)
    reapplied = (await read_updates(reset))[UPDATE_ID]
    assert boundary < reapplied.admitted < reapplied.accepted
    assert reapplied.completed == 0

    # Release only the reset run and verify that the Update changes state once.
    await reset.signal(Workflow.release)
    assert await reset.get_update_handle(UPDATE_ID).result() == 3
    assert await finish_run(reset) == 3
    updates = await read_updates(reset)
    assert updates.keys() == {UPDATE_ID}
    assert updates[UPDATE_ID].completed > reapplied.accepted


async def start_run(
    runner: Runner,
    started: WorkflowHandle | None = None,
) -> tuple[WorkflowHandle, int]:
    if started is None:
        started = await runner.start_single_parameterless_workflow()
    run_id = started.first_execution_run_id
    assert run_id
    run = runner.client.get_workflow_handle(started.id, run_id=run_id)
    event = await wait_for_event(
        run, lambda e: e.HasField("workflow_task_completed_event_attributes")
    )
    return run, event.event_id


async def reset_run(
    runner: Runner,
    original: WorkflowHandle,
    boundary: int,
    *excludes: ResetReapplyExcludeType.ValueType,
) -> WorkflowHandle:
    original_id = original.run_id
    assert original_id
    reset = await runner.client.workflow_service.reset_workflow_execution(
        ResetWorkflowExecutionRequest(
            namespace=runner.namespace,
            workflow_execution=WorkflowExecution(
                workflow_id=original.id, run_id=original_id
            ),
            reason="verify Update reapplication",
            request_id=str(uuid.uuid4()),
            workflow_task_finish_event_id=boundary,
            reset_reapply_exclude_types=excludes,
        )
    )
    assert reset.run_id and reset.run_id != original_id
    run = runner.client.get_workflow_handle(original.id, run_id=reset.run_id)
    event = await wait_for_event(run, lambda e: e.event_id == boundary)
    failure = event.workflow_task_failed_event_attributes
    assert (
        failure.cause
        == WorkflowTaskFailedCause.WORKFLOW_TASK_FAILED_CAUSE_RESET_WORKFLOW
    )
    assert failure.base_run_id == original_id
    assert failure.new_run_id == reset.run_id
    return run


async def finish_run(run: WorkflowHandle) -> int:
    await run.signal(Workflow.finish)
    return await run.result(follow_runs=False)


async def wait_for_acceptance(run: WorkflowHandle) -> None:
    await wait_for_event(
        run,
        lambda e: (
            e.workflow_execution_update_accepted_event_attributes.protocol_instance_id
            == UPDATE_ID
        ),
    )


async def wait_for_event(
    handle: WorkflowHandle, predicate: Callable[[HistoryEvent], bool]
) -> HistoryEvent:
    async with asyncio.timeout(30):
        while True:
            async for event in handle.fetch_history_events():
                if predicate(event):
                    return event
            await asyncio.sleep(0.1)


@dataclass
class UpdateEvents:
    admitted: int = 0
    accepted: int = 0
    completed: int = 0


async def read_updates(handle: WorkflowHandle) -> dict[str, UpdateEvents]:
    updates: dict[str, UpdateEvents] = {}
    accepted: dict[int, UpdateEvents] = {}
    async for event in handle.fetch_history_events():
        if event.HasField("workflow_execution_update_admitted_event_attributes"):
            admission = event.workflow_execution_update_admitted_event_attributes
            assert (
                admission.origin
                == UpdateAdmittedEventOrigin.UPDATE_ADMITTED_EVENT_ORIGIN_REAPPLY
            )
            events = updates.setdefault(
                admission.request.meta.update_id, UpdateEvents()
            )
            assert events.admitted == 0
            events.admitted = event.event_id
        if event.HasField("workflow_execution_update_accepted_event_attributes"):
            acceptance = event.workflow_execution_update_accepted_event_attributes
            events = updates.setdefault(acceptance.protocol_instance_id, UpdateEvents())
            assert events.accepted == 0
            events.accepted = event.event_id
            accepted[event.event_id] = events
        if event.HasField("workflow_execution_update_completed_event_attributes"):
            completion = event.workflow_execution_update_completed_event_attributes
            events = accepted[completion.accepted_event_id]
            assert events.completed == 0
            events.completed = event.event_id
        assert not event.HasField("workflow_execution_update_rejected_event_attributes")
    return updates


register_feature(workflows=[Workflow], check_result=check_result)
