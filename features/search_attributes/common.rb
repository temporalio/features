# frozen_string_literal: true

require 'securerandom'
require 'temporalio/client'
require 'temporalio/workflow'

module TypedSearchAttributeFeature
  KEYWORD = Temporalio::SearchAttributes::Key.new('FeaturesKeyword',
                                                  Temporalio::SearchAttributes::IndexedValueType::KEYWORD)
  NUMBER = Temporalio::SearchAttributes::Key.new('FeaturesInt',
                                                 Temporalio::SearchAttributes::IndexedValueType::INTEGER)

  def self.check_workflow_values(keyword, number)
    attrs = Temporalio::Workflow.search_attributes
    return if [attrs&.[](KEYWORD), attrs&.[](NUMBER)] == [keyword, number]

    raise Temporalio::Error::ApplicationError, 'Unexpected typed workflow search attributes'
  end

  def self.start(client, task_queue, workflow)
    attrs = Temporalio::SearchAttributes.new
    attrs[KEYWORD] = 'old'
    attrs[NUMBER] = 1
    client.start_workflow(
      workflow, id: SecureRandom.uuid, task_queue: task_queue,
                execution_timeout: 60, search_attributes: attrs
    )
  end

  def self.check_stage(client, handle, keyword, number)
    attrs = handle.describe.search_attributes
    actual = [attrs&.[](KEYWORD), attrs&.[](NUMBER)]
    raise "Unexpected Describe search attributes: #{actual.inspect}" unless actual == [keyword, number]

    predicate = if keyword.nil?
                  "FeaturesKeyword IS NULL AND FeaturesInt IS NULL AND ExecutionStatus = 'Running'"
                else
                  "FeaturesKeyword = '#{keyword}' AND FeaturesInt = #{number}"
                end
    query = "WorkflowId = '#{handle.id}' AND #{predicate}"
    deadline = Process.clock_gettime(Process::CLOCK_MONOTONIC) + 10
    loop do
      remaining = deadline - Process.clock_gettime(Process::CLOCK_MONOTONIC)
      break if remaining <= 0

      options = Temporalio::Client::RPCOptions.new(timeout: remaining)
      return if client.list_workflows(query, rpc_options: options).any? do |item|
        item.run_id == handle.first_execution_run_id
      end

      sleep [0.1, remaining].min
    end
    raise "Visibility did not find the run: #{query}"
  end

  def self.check_started(events)
    check_history_values(events.first.workflow_execution_started_event_attributes.search_attributes, 'old', 1)
  end

  def self.check_history_values(attrs, keyword, number)
    converter = Temporalio::Converters::DataConverter.default
    actual = [KEYWORD, NUMBER].map do |key|
      payload = attrs.indexed_fields[key.name]
      raise "Missing history search attribute #{key.name}" unless payload

      converter.from_payload(payload)
    end
    raise "Unexpected history search attributes: #{actual.inspect}" unless actual == [keyword, number]
  end
end
