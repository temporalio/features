import asyncio
from datetime import timedelta

from temporalio import activity, workflow
from temporalio.common import RetryPolicy
from temporalio.exceptions import (
    ActivityError,
    ApplicationError,
    TimeoutError,
    TimeoutType,
)
from temporalio.worker import WorkerConfig

from harness.python.feature import Runner, register_feature


@workflow.defn
class Workflow:
    @workflow.run
    async def run(self) -> str:
        handle = workflow.start_activity(
            cancel_success,
            schedule_to_close_timeout=timedelta(seconds=30),
            retry_policy=RetryPolicy(maximum_attempts=1),
        )
        handle1 = workflow.start_activity(
            cancel_failure,
            schedule_to_close_timeout=timedelta(seconds=30),
            retry_policy=RetryPolicy(maximum_attempts=1),
        )
        handle2 = workflow.start_activity(
            cancel_ignore,
            # Long enough for a slow pickup, shorter than cancel_ignore's 15s sleep.
            schedule_to_close_timeout=timedelta(seconds=10),
            retry_policy=RetryPolicy(maximum_attempts=1),
        )

        await handle

        try:
            await handle1
            raise ApplicationError(
                "expected activity to fail with 'worker is shutting down'"
            )
        except ActivityError as err:
            if (
                not isinstance(err.cause, ApplicationError)
                or err.cause.message != "worker is shutting down"
            ):
                raise ApplicationError(
                    "expected activity to fail with 'worker is shutting down'"
                ) from err

        try:
            await handle2
            raise ApplicationError(
                "expected activity to fail with ScheduleToClose timeout"
            )
        except ActivityError as err:
            if (
                not isinstance(err.cause, TimeoutError)
                or err.cause.type != TimeoutType.SCHEDULE_TO_CLOSE
            ):
                raise ApplicationError(
                    "expected activity to fail with ScheduleToClose timeout"
                ) from err

        return "done"


_cancel_success_started = asyncio.Event()
_cancel_failure_started = asyncio.Event()
_cancel_ignore_started = asyncio.Event()


@activity.defn
async def cancel_success() -> None:
    _cancel_success_started.set()
    await activity.wait_for_worker_shutdown()


@activity.defn
async def cancel_failure() -> None:
    _cancel_failure_started.set()
    await activity.wait_for_worker_shutdown()
    raise ApplicationError("worker is shutting down")


@activity.defn
async def cancel_ignore() -> None:
    _cancel_ignore_started.set()
    # Keep sleeping through the worker shutdown cancellation.
    loop = asyncio.get_running_loop()
    deadline = loop.time() + 15
    while (remaining := deadline - loop.time()) > 0:
        try:
            await asyncio.sleep(remaining)
        except asyncio.CancelledError:
            pass


async def start(runner: Runner):
    handle = await runner.start_single_parameterless_workflow()

    # Stop the worker only after it is running all three activities.
    # Otherwise the restarted worker can pick them up and they wait out their timeout.
    await asyncio.wait_for(
        asyncio.gather(
            _cancel_success_started.wait(),
            _cancel_failure_started.wait(),
            _cancel_ignore_started.wait(),
        ),
        timeout=10,
    )

    await runner.stop_worker()
    runner.start_worker()
    return handle


register_feature(
    workflows=[Workflow],
    activities=[cancel_success, cancel_failure, cancel_ignore],
    start=start,
    expect_run_result="done",
    worker_config=WorkerConfig(graceful_shutdown_timeout=timedelta(seconds=1)),
)
