# frozen_string_literal: true

require 'temporalio/api'
require 'temporalio/runtime'
require 'temporalio/workflow'

require 'harness'

class WorkerHeartbeatingWorkflow < Temporalio::Workflow::Definition
  def execute; end
end

start = proc do |client, task_queue, _feature|
  service = client.workflow_service
  namespace = client.namespace
  request = Temporalio::Api::WorkflowService::V1::ListWorkersRequest.new(
    namespace: namespace, query: "TaskQueue=\"#{task_queue}\""
  )
  deadline = Process.clock_gettime(Process::CLOCK_MONOTONIC) + 30
  instance_key = nil
  first_heartbeat = nil
  loop do
    remaining = deadline - Process.clock_gettime(Process::CLOCK_MONOTONIC)
    if remaining <= 0
      raise "Timed out waiting for recurring heartbeat on #{task_queue} (instance #{instance_key.inspect})"
    end

    rpc_options = Temporalio::Client::RPCOptions.new(timeout: remaining)
    # 1. List workers
    unless instance_key
      response = service.list_workers(request, rpc_options: rpc_options)
      listed = response.workers_info.find { |info| info.worker_heartbeat&.task_queue == task_queue }
      if listed
        instance_key = listed.worker_heartbeat.worker_instance_key
        raise 'Listed worker has no instance key' if instance_key.empty?
      end
    end
    # 2. Describe the worker
    if instance_key
      response = service.describe_worker(
        Temporalio::Api::WorkflowService::V1::DescribeWorkerRequest.new(
          namespace: namespace, worker_instance_key: instance_key
        ),
        rpc_options: rpc_options
      )
      heartbeat = response.worker_info&.worker_heartbeat
      unless heartbeat&.worker_instance_key == instance_key && heartbeat.task_queue == task_queue
        raise "Described worker does not match instance #{instance_key} and queue #{task_queue}"
      end
      raise "Described worker #{instance_key} has no heartbeat timestamp" unless heartbeat.heartbeat_time

      time = heartbeat.heartbeat_time.to_time
      # 3. Recurring heartbeat
      break if first_heartbeat && time > first_heartbeat

      first_heartbeat ||= time
    end
    sleep 0.25
  end
end

Harness.register_feature(
  workflows: [WorkerHeartbeatingWorkflow],
  start: start,
  check_result: proc { |_handle, _feature| },
  client_options: { runtime: Temporalio::Runtime.new(worker_heartbeat_interval: 1) }
)
