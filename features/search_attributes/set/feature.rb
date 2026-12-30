# frozen_string_literal: true

require 'harness'

require_relative '../common'

class SetWorkflow < Temporalio::Workflow::Definition
  def execute
    # 1. Workflow info
    TypedSearchAttributeFeature.check_workflow_values('old', 1)
    nil
  end
end

Harness.register_feature(
  workflows: [SetWorkflow],
  start: proc do |client, task_queue, _|
    handle = TypedSearchAttributeFeature.start(client, task_queue, SetWorkflow)
    handle.result
    # 2. Describe; 3. Visibility
    TypedSearchAttributeFeature.check_stage(client, handle, 'old', 1)
    # 2. History
    events = handle.fetch_history.events
    TypedSearchAttributeFeature.check_started(events)
    handle
  end
)
