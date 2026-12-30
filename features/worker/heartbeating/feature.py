import asyncio
from datetime import timedelta

from temporalio import workflow
from temporalio.api.workflowservice.v1 import DescribeWorkerRequest, ListWorkersRequest
from temporalio.client import WorkflowHandle
from temporalio.runtime import Runtime, TelemetryConfig

from harness.python.feature import Runner, register_feature


@workflow.defn
class Workflow:
    @workflow.run
    async def run(self) -> None:
        pass


async def check_result(runner: Runner, handle: WorkflowHandle) -> None:
    await handle.result()
    service = runner.client.workflow_service
    request = ListWorkersRequest(
        namespace=runner.namespace, query=f'TaskQueue="{runner.task_queue}"'
    )
    instance_key = ""
    first_heartbeat = None
    try:
        async with asyncio.timeout(30):
            while True:
                # 1. List workers
                if not instance_key:
                    response = await service.list_workers(request)
                    for info in response.workers_info:
                        heartbeat = info.worker_heartbeat
                        if heartbeat.task_queue == runner.task_queue:
                            instance_key = heartbeat.worker_instance_key
                            assert instance_key, "listed worker has no instance key"
                            break
                # 2. Describe the worker
                if instance_key:
                    description = await service.describe_worker(
                        DescribeWorkerRequest(
                            namespace=runner.namespace, worker_instance_key=instance_key
                        )
                    )
                    heartbeat = description.worker_info.worker_heartbeat
                    assert heartbeat.worker_instance_key == instance_key
                    assert heartbeat.task_queue == runner.task_queue
                    assert heartbeat.HasField("heartbeat_time"), (
                        "described worker has no heartbeat timestamp"
                    )
                    heartbeat_time = heartbeat.heartbeat_time.ToNanoseconds()
                    # 3. Recurring heartbeat
                    if first_heartbeat is None:
                        first_heartbeat = heartbeat_time
                    elif heartbeat_time > first_heartbeat:
                        return
                await asyncio.sleep(0.25)
    except TimeoutError as err:
        raise AssertionError(
            f"Timed out waiting for recurring heartbeat on {runner.task_queue!r} "
            f"(instance {instance_key!r})"
        ) from err


if not workflow.unsafe.in_sandbox():
    register_feature(
        workflows=[Workflow],
        check_result=check_result,
        additional_client_config={
            "runtime": Runtime(
                telemetry=TelemetryConfig(),
                worker_heartbeat_interval=timedelta(seconds=1),
            ),
        },
    )
