# frozen_string_literal: true

require 'temporalio/activity'
require 'temporalio/cancellation'
require 'temporalio/retry_policy'
require 'temporalio/runtime'
require 'temporalio/workflow'
require 'temporalio/workflow/future'

require 'harness'

class ActivityCancelWithoutHeartbeat < Temporalio::Activity::Definition
  activity_cancel_raise false

  def execute
    context = Temporalio::Activity::Context.current
    info = context.info
    handle = context.client.workflow_handle(info.workflow_id, run_id: info.workflow_run_id)
    handle.signal(WorkflowCancelWithoutHeartbeat.activity_started)
    context.cancellation.wait
    details = context.cancellation_details
    unless details&.cancel_requested? && !details.timed_out?
      raise Temporalio::Error::ApplicationError.new(
        'Expected a cancellation request, not a timeout', non_retryable: true
      )
    end

    handle.signal(WorkflowCancelWithoutHeartbeat.activity_canceled)
    context.cancellation.check!
  end
end

class WorkflowCancelWithoutHeartbeat < Temporalio::Workflow::Definition
  def execute
    cancellation, cancel = Temporalio::Cancellation.new(Temporalio::Workflow.cancellation)
    result = Temporalio::Workflow::Future.new do
      Temporalio::Workflow.execute_activity(
        ActivityCancelWithoutHeartbeat,
        start_to_close_timeout: 30,
        retry_policy: Temporalio::RetryPolicy.new(max_attempts: 1),
        disable_eager_execution: true,
        cancellation: cancellation,
        cancellation_type: Temporalio::Workflow::ActivityCancellationType::WAIT_CANCELLATION_COMPLETED
      )
    end

    Temporalio::Workflow.wait_condition { @started }
    cancel.call
    begin
      result.wait
      raise Temporalio::Error::ApplicationError, 'Expected activity cancellation error'
    rescue Temporalio::Error::ActivityError => e
      raise unless e.cause.is_a?(Temporalio::Error::CanceledError)
    end

    Temporalio::Workflow.timeout(5, Temporalio::Error::ApplicationError, 'Activity did not acknowledge cancellation') do
      Temporalio::Workflow.wait_condition { @canceled }
    end
    nil
  end

  workflow_signal
  def activity_started
    @started = true
  end

  workflow_signal
  def activity_canceled
    @canceled = true
  end
end

Harness.register_feature(
  workflows: [WorkflowCancelWithoutHeartbeat],
  activities: [ActivityCancelWithoutHeartbeat],
  client_options: { runtime: Temporalio::Runtime.new(worker_heartbeat_interval: 1) }
)
