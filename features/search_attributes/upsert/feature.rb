# frozen_string_literal: true

require 'harness'

require_relative '../common'

class UpsertWorkflow < Temporalio::Workflow::Definition
  def execute
    TypedSearchAttributeFeature.check_workflow_values('old', 1)
    # Keep the run open so the close record cannot mask an unindexed unset.
    Temporalio::Workflow.wait_condition { @finished }
    nil
  end

  workflow_update
  def change(unset)
    if unset
      # 2. Unset
      Temporalio::Workflow.upsert_search_attributes(
        TypedSearchAttributeFeature::KEYWORD.value_unset, TypedSearchAttributeFeature::NUMBER.value_unset
      )
      TypedSearchAttributeFeature.check_workflow_values(nil, nil)
    else
      # 1. Overwrite
      Temporalio::Workflow.upsert_search_attributes(TypedSearchAttributeFeature::KEYWORD.value_set('new'))
      TypedSearchAttributeFeature.check_workflow_values('new', 1)
    end
    nil
  end

  workflow_signal
  def finish
    @finished = true
  end
end

Harness.register_feature(
  workflows: [UpsertWorkflow],
  start: proc do |client, task_queue, _|
    handle = TypedSearchAttributeFeature.start(client, task_queue, UpsertWorkflow)
    TypedSearchAttributeFeature.check_stage(client, handle, 'old', 1)
    # 1. Overwrite
    handle.execute_update(UpsertWorkflow.change, false)
    TypedSearchAttributeFeature.check_stage(client, handle, 'new', 1)
    # 2. Unset while running
    handle.execute_update(UpsertWorkflow.change, true)
    TypedSearchAttributeFeature.check_stage(client, handle, nil, nil)
    # Signal only after Visibility shows both keys unset on the running execution.
    handle.signal(UpsertWorkflow.finish)
    handle.result

    # 3. History
    events = handle.fetch_history.events
    TypedSearchAttributeFeature.check_started(events)
    updates = events.filter_map(&:upsert_workflow_search_attributes_event_attributes)
    raise "Expected two upsert events, got #{updates.size}" unless updates.size == 2

    overwrite = updates[0].search_attributes.indexed_fields
    raise 'Overwrite history event contains the untouched Int' if overwrite[TypedSearchAttributeFeature::NUMBER.name]

    payload = overwrite[TypedSearchAttributeFeature::KEYWORD.name]
    unless payload && Temporalio::Converters::DataConverter.default.from_payload(payload) == 'new'
      raise 'Overwrite history event is missing the new Keyword'
    end

    TypedSearchAttributeFeature.check_history_values(updates[1].search_attributes, nil, nil)
    handle
  end
)
