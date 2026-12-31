package local_activity.cancel_try_cancel;

import io.temporal.sdkfeatures.Feature;
import io.temporal.sdkfeatures.Run;
import io.temporal.sdkfeatures.Runner;
import io.temporal.sdkfeatures.SimpleWorkflow;

public interface feature extends Feature, SimpleWorkflow {
  class Impl implements feature {
    private static final String UNSUPPORTED =
        "Java SDK does not implement cancellation of running local activities";

    @Override
    public Run execute(Runner runner) {
      runner.skip(UNSUPPORTED);
      return null;
    }

    @Override
    public void workflow() {
      throw new UnsupportedOperationException(UNSUPPORTED);
    }
  }
}
