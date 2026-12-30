# frozen_string_literal: true

require 'securerandom'

require 'temporalio/client'
require 'temporalio/workflow'

require 'harness'

class ScheduleDuplicateErrorWorkflow < Temporalio::Workflow::Definition
  def execute; end
end

start = proc do |client, task_queue, _feature|
  schedule_id = "schedule-duplicate-error-#{SecureRandom.uuid}"
  schedule = Temporalio::Client::Schedule.new(
    action: Temporalio::Client::Schedule::Action::StartWorkflow.new(
      ScheduleDuplicateErrorWorkflow,
      id: "wf-#{SecureRandom.uuid}",
      task_queue: task_queue
    ),
    spec: Temporalio::Client::Schedule::Spec.new(
      intervals: [Temporalio::Client::Schedule::Spec::Interval.new(every: 3600)]
    ),
    state: Temporalio::Client::Schedule::State.new(paused: true)
  )
  handle = client.create_schedule(schedule_id, schedule)

  begin
    client.create_schedule(schedule_id, schedule)
  rescue Temporalio::Error::ScheduleAlreadyRunningError
    # Expected error on duplicate creation.
  else
    raise 'Expected Temporalio::Error::ScheduleAlreadyRunningError'
  ensure
    handle.delete
  end

  client.start_workflow(
    ScheduleDuplicateErrorWorkflow,
    id: "wf-#{SecureRandom.uuid}",
    task_queue: task_queue,
    execution_timeout: 60
  )
end

Harness.register_feature(workflows: [ScheduleDuplicateErrorWorkflow], start: start)
