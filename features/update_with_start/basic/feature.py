import uuid
from datetime import timedelta

from temporalio import workflow
from temporalio.client import (
    WithStartWorkflowOperation,
    WorkflowHandle,
    WorkflowUpdateFailedError,
)
from temporalio.common import WorkflowIDConflictPolicy
from temporalio.exceptions import ApplicationError, WorkflowAlreadyStartedError

from harness.python.feature import Runner, register_feature


@workflow.defn
class Workflow:
    @workflow.init
    def __init__(self, initial: str) -> None:
        self._state = initial
        self._counter = 0
        self._finished = False

    @workflow.run
    async def run(self, initial: str) -> str:
        await workflow.wait_condition(lambda: self._finished)
        return f"{self._state}:{self._counter}"

    @workflow.update
    async def add(self, delta: int) -> str:
        self._counter += delta
        return f"{self._state}:{self._counter}"

    @add.validator
    def validate_add(self, delta: int) -> None:
        if delta < 0:
            raise ApplicationError(
                f"delta must be non-negative: {delta}", type="InvalidDelta"
            )

    @workflow.signal
    def finish(self) -> None:
        self._finished = True


async def start(runner: Runner) -> WorkflowHandle:
    await runner.skip_if_update_unsupported()

    wf_id = f"update-with-start-{uuid.uuid4()}"

    # 1. New run
    start_op1 = WithStartWorkflowOperation(
        Workflow.run,
        "start-1",
        id=wf_id,
        task_queue=runner.task_queue,
        execution_timeout=timedelta(minutes=1),
        id_conflict_policy=WorkflowIDConflictPolicy.USE_EXISTING,
    )
    res1 = await runner.client.execute_update_with_start_workflow(
        Workflow.add,
        1,
        start_workflow_operation=start_op1,
    )
    assert res1 == "start-1:1"
    run1 = await start_op1.workflow_handle()
    assert run1.id == wf_id
    run1_id = run1.first_execution_run_id
    assert run1_id

    # 2. USE_EXISTING attaches to existing run without applying replacement start input
    start_op2 = WithStartWorkflowOperation(
        Workflow.run,
        "start-replacement",
        id=wf_id,
        task_queue=runner.task_queue,
        execution_timeout=timedelta(minutes=1),
        id_conflict_policy=WorkflowIDConflictPolicy.USE_EXISTING,
    )
    res2 = await runner.client.execute_update_with_start_workflow(
        Workflow.add,
        2,
        start_workflow_operation=start_op2,
    )
    assert res2 == "start-1:3"
    run2 = await start_op2.workflow_handle()
    assert run2.first_execution_run_id == run1_id

    # 3. FAIL fails on already-running workflow and leaves it untouched
    start_op_fail = WithStartWorkflowOperation(
        Workflow.run,
        "start-fail",
        id=wf_id,
        task_queue=runner.task_queue,
        execution_timeout=timedelta(minutes=1),
        id_conflict_policy=WorkflowIDConflictPolicy.FAIL,
    )
    try:
        await runner.client.execute_update_with_start_workflow(
            Workflow.add,
            10,
            start_workflow_operation=start_op_fail,
        )
        raise RuntimeError("Expected WorkflowAlreadyStartedError")
    except WorkflowAlreadyStartedError:
        try:
            await start_op_fail.workflow_handle()
            raise RuntimeError("Expected WorkflowAlreadyStartedError from start op")
        except WorkflowAlreadyStartedError:
            pass

    # 4. Duplicate Update ID applies the state change only once
    dedupe_update_id = "update-with-start-dedupe"
    for _ in range(2):
        start_op_dedupe = WithStartWorkflowOperation(
            Workflow.run,
            "start-dedupe",
            id=wf_id,
            task_queue=runner.task_queue,
            execution_timeout=timedelta(minutes=1),
            id_conflict_policy=WorkflowIDConflictPolicy.USE_EXISTING,
        )
        res_dedupe = await runner.client.execute_update_with_start_workflow(
            Workflow.add,
            5,
            id=dedupe_update_id,
            start_workflow_operation=start_op_dedupe,
        )
        assert res_dedupe == "start-1:8"

    # 5. Validator rejection returns an error and records no WorkflowExecutionUpdateAccepted event
    reject_wf_id = f"update-with-start-reject-{uuid.uuid4()}"
    start_op_reject = WithStartWorkflowOperation(
        Workflow.run,
        "start-reject",
        id=reject_wf_id,
        task_queue=runner.task_queue,
        execution_timeout=timedelta(minutes=1),
        id_conflict_policy=WorkflowIDConflictPolicy.FAIL,
    )
    try:
        await runner.client.execute_update_with_start_workflow(
            Workflow.add,
            -1,
            start_workflow_operation=start_op_reject,
        )
        raise RuntimeError("Expected WorkflowUpdateFailedError")
    except WorkflowUpdateFailedError as err:
        assert isinstance(err.cause, ApplicationError)
        assert err.cause.type == "InvalidDelta"

    reject_run = await start_op_reject.workflow_handle()
    await reject_run.signal(Workflow.finish)
    assert await reject_run.result() == "start-reject:0"

    async for event in reject_run.fetch_history_events():
        assert not event.HasField("workflow_execution_update_accepted_event_attributes")
        assert not event.HasField("workflow_execution_update_rejected_event_attributes")

    await run1.signal(Workflow.finish)
    return run1


async def check_result(runner: Runner, handle: WorkflowHandle) -> None:
    assert await handle.result() == "start-1:8"

    completed_updates = 0
    async for event in handle.fetch_history_events():
        assert not event.HasField("workflow_execution_update_rejected_event_attributes")
        if event.HasField("workflow_execution_update_completed_event_attributes"):
            completed_updates += 1
    assert completed_updates == 3


register_feature(
    workflows=[Workflow],
    start=start,
    check_result=check_result,
)
