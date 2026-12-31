# frozen_string_literal: true

require 'temporalio/activity'
require 'temporalio/retry_policy'
require 'temporalio/workflow'

require 'harness'

class PersistentBackoffActivity < Temporalio::Activity::Definition
  def execute(input)
    attempt = Temporalio::Activity::Context.current.info.attempt
    raise Temporalio::Error::ApplicationError, 'first attempt fails' if attempt == 1

    "#{input}:#{attempt}"
  end
end

class PersistentBackoffWorkflow < Temporalio::Workflow::Definition
  RETRY_BACKOFF = 4

  def execute
    Temporalio::Workflow.execute_local_activity(
      PersistentBackoffActivity,
      'retry-input',
      schedule_to_close_timeout: 60,
      local_retry_threshold: 1,
      retry_policy: Temporalio::RetryPolicy.new(initial_interval: RETRY_BACKOFF, max_attempts: 2)
    )
  end
end

check_result = proc do |handle, _feature|
  result = handle.result
  raise "Expected retry-input:2, got #{result.inspect}" unless result == 'retry-input:2'

  events = handle.fetch_history.events
  marker = events.find do |event|
    attrs = event.marker_recorded_event_attributes
    attrs&.marker_name == 'core_local_activity' && attrs.failure
  end&.marker_recorded_event_attributes
  raise 'no local activity failure marker recorded in history' unless marker

  timer = events.find do |event|
    attrs = event.timer_started_event_attributes
    timeout = attrs&.start_to_fire_timeout
    timeout&.seconds == PersistentBackoffWorkflow::RETRY_BACKOFF && timeout.nanos.zero? &&
      attrs.workflow_task_completed_event_id == marker.workflow_task_completed_event_id
  end
  raise 'no retry backoff timer started in the same workflow task as the failure marker' unless timer

  unless events.any? { |event| event.timer_fired_event_attributes&.started_event_id == timer.event_id }
    raise 'retry backoff timer did not fire'
  end
end

Harness.register_feature(
  workflows: [PersistentBackoffWorkflow],
  activities: [PersistentBackoffActivity],
  check_result: check_result
)
