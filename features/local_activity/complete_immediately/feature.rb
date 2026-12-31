# frozen_string_literal: true

require 'temporalio/activity'
require 'temporalio/workflow'

require 'harness'

class ImmediateLocalActivity < Temporalio::Activity::Definition
  def execute
    'echo'
  end
end

class ImmediateLocalActivityWorkflow < Temporalio::Workflow::Definition
  def execute
    Temporalio::Workflow.execute_local_activity(ImmediateLocalActivity, start_to_close_timeout: 60)
  end
end

check_result = proc do |handle, _feature|
  result = handle.result
  raise "Expected result 'echo', got #{result.inspect}" unless result == 'echo'

  events = handle.fetch_history.events
  first_completed = events.find(&:workflow_task_completed_event_attributes)
  raise 'no completed workflow task recorded in history' unless first_completed

  marker = events.map(&:marker_recorded_event_attributes).find { |attrs| attrs&.marker_name == 'core_local_activity' }
  raise 'no local activity marker recorded in history' unless marker
  unless marker.workflow_task_completed_event_id == first_completed.event_id
    raise 'local activity marker was not recorded by the first completed workflow task'
  end
end

Harness.register_feature(
  workflows: [ImmediateLocalActivityWorkflow],
  activities: [ImmediateLocalActivity],
  check_result: check_result
)
