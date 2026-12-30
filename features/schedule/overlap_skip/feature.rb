# frozen_string_literal: true

require 'securerandom'

require 'temporalio/client'
require 'temporalio/workflow'

require 'harness'

class ScheduleOverlapSkipWorkflow < Temporalio::Workflow::Definition
  def execute
    Temporalio::Workflow.wait_condition { @unblocked }
  end

  workflow_signal
  def unblock
    @unblocked = true
  end
end

start = proc do |client, task_queue, _feature|
  # 1. Create a paused SKIP schedule with a blocking workflow.
  schedule_type = Temporalio::Client::Schedule
  handle = client.create_schedule(
    SecureRandom.uuid,
    schedule_type.new(
      action: schedule_type::Action::StartWorkflow.new(
        ScheduleOverlapSkipWorkflow, id: SecureRandom.uuid, task_queue: task_queue
      ),
      spec: schedule_type::Spec.new(intervals: [schedule_type::Spec::Interval.new(every: 3600)]),
      policy: schedule_type::Policy.new(overlap: schedule_type::OverlapPolicy::SKIP),
      state: schedule_type::State.new(paused: true)
    )
  )

  wait_for = lambda do |running, skipped|
    deadline = Process.clock_gettime(Process::CLOCK_MONOTONIC) + 10
    loop do
      info = handle.describe.info
      break info if info.running_actions.size == running && info.num_actions == 1 &&
                    info.num_actions_skipped_overlap == skipped

      raise "Expected #{running} running and #{skipped} skipped actions" if
        Process.clock_gettime(Process::CLOCK_MONOTONIC) >= deadline

      sleep 0.1
    end
  end

  begin
    # 2. Trigger once and verify one action is running.
    handle.trigger
    wait_for.call(1, 0)

    # 3. Trigger again while the first action is running and verify the trigger is skipped due to overlap.
    handle.trigger
    execution = wait_for.call(1, 1).running_actions.first

    # 4. Unblock the workflow and verify one action was taken and one was skipped due to overlap.
    workflow_handle = client.workflow_handle(execution.workflow_id, run_id: execution.first_execution_run_id)
    workflow_handle.signal(ScheduleOverlapSkipWorkflow.unblock)
    workflow_handle.result

    wait_for.call(0, 1)
    workflow_handle
  ensure
    handle.delete
  end
end

Harness.register_feature(workflows: [ScheduleOverlapSkipWorkflow], start: start)
