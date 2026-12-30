# frozen_string_literal: true

require 'temporalio/activity'
require 'temporalio/cancellation'
require 'temporalio/retry_policy'
require 'temporalio/workflow'

require 'harness'

class LocalTryCancelActivity < Temporalio::Activity::Definition
  def execute
    context = Temporalio::Activity::Context.current
    handle = context.client.workflow_handle(context.info.workflow_id, run_id: context.info.workflow_run_id)
    begin
      handle.signal(LocalTryCancelWorkflow.activity_started)
      context.cancellation.wait
    rescue Temporalio::Error::CanceledError
      raise unless context.cancellation.canceled?
    end
    handle.signal(LocalTryCancelWorkflow.activity_cancelled)
    handle.result
  end
end

class LocalTryCancelWorkflow < Temporalio::Workflow::Definition
  def execute
    cancellation, cancel = Temporalio::Cancellation.new
    execution = Temporalio::Workflow::Future.new do
      Temporalio::Workflow.execute_local_activity(
        LocalTryCancelActivity,
        schedule_to_close_timeout: 45,
        retry_policy: Temporalio::RetryPolicy.new(max_attempts: 1),
        cancellation:,
        cancellation_type: Temporalio::Workflow::ActivityCancellationType::TRY_CANCEL
      )
    end
    Temporalio::Workflow.wait_condition { @started }
    cancel.call
    begin
      execution.wait
      raise Temporalio::Error::ApplicationError, 'expected local activity cancellation'
    rescue Temporalio::Error::ActivityError => e
      raise unless e.cause.is_a?(Temporalio::Error::CanceledError)
    end
    Temporalio::Workflow.wait_condition { @cancelled }
    'cancelled'
  end

  workflow_signal
  def activity_started
    @started = true
  end

  workflow_signal
  def activity_cancelled
    @cancelled = true
  end
end

check_result = proc do |handle, _feature|
  raise 'expected cancelled local activity result' unless handle.result == 'cancelled'

  events = handle.fetch_history.events
  raise 'unexpected server-side activity cancellation' if events.any?(&:activity_task_cancel_requested_event_attributes)

  unless events.any? do |event|
    marker = event.marker_recorded_event_attributes
    marker&.marker_name == 'core_local_activity' && marker.failure&.canceled_failure_info
  end
    raise 'no cancelled local activity marker recorded in history'
  end
end

Harness.register_feature(
  workflows: [LocalTryCancelWorkflow],
  activities: [LocalTryCancelActivity],
  check_result: check_result
)
