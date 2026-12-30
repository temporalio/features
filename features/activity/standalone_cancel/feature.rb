# frozen_string_literal: true

require 'securerandom'

require 'temporalio/activity'
require 'temporalio/client'

require 'harness'

class StandaloneHeartbeatUntilCanceledActivity < Temporalio::Activity::Definition
  def execute
    context = Temporalio::Activity::Context.current
    loop do
      context.cancellation.check!
      context.heartbeat('running')
      sleep(0.1)
    end
  end
end

start = proc do |client, task_queue, _feature|
  # 1. Start the heartbeating standalone activity.
  client.start_activity(
    StandaloneHeartbeatUntilCanceledActivity,
    id: SecureRandom.uuid,
    task_queue: task_queue,
    start_to_close_timeout: 60,
    heartbeat_timeout: 5,
    retry_policy: Temporalio::RetryPolicy.new(max_attempts: 1)
  )
end

check_result = proc do |handle, _feature|
  # 2. Wait for a recorded heartbeat from the running activity.
  running = Temporalio::Client::ActivityExecutionStatus::RUNNING
  deadline = Process.clock_gettime(Process::CLOCK_MONOTONIC) + 30
  loop do
    if Process.clock_gettime(Process::CLOCK_MONOTONIC) >= deadline
      raise 'Activity did not record a heartbeat before the deadline'
    end

    desc = handle.describe
    break if desc.status == running && desc.total_heartbeat_count.positive?

    sleep(0.1)
  end

  # 3. Cancel the activity through its handle.
  handle.cancel

  # 4. Assert the handle result fails with cancellation.
  begin
    handle.result
    raise 'Expected an activity cancellation error'
  rescue Temporalio::Error::ActivityFailedError => e
    raise unless e.cause.is_a?(Temporalio::Error::CanceledError)
  end

  # 5. Assert the terminal status is Canceled.
  status = handle.describe.status
  canceled = Temporalio::Client::ActivityExecutionStatus::CANCELED
  raise "Expected status #{canceled}, got #{status}" unless status == canceled
end

Harness.register_feature(
  workflows: [],
  activities: [StandaloneHeartbeatUntilCanceledActivity],
  start: start,
  check_result: check_result
)
