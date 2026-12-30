import { randomUUID } from 'node:crypto';
import { promises as fs } from 'fs';
import { setTimeout } from 'timers/promises';
import * as path from 'path';
import {
  Connection,
  Client,
  WorkflowHandleWithFirstExecutionRunId,
  WorkflowHandle,
  WorkflowStartOptions,
  TLSConfig,
  ConnectionOptions,
  ClientOptions,
} from '@temporalio/client';
import * as proto from '@temporalio/proto';
import { DataConverter, UntypedActivities, Workflow, WorkflowResultType } from '@temporalio/common';
import {
  DefaultLogger,
  IllegalStateError,
  Worker,
  WorkerOptions,
  NativeConnection,
  NativeConnectionOptions,
  Runtime,
  RuntimeOptions,
} from '@temporalio/worker';
import { ConnectionInjectorInterceptor } from './activity-interceptors';
import type { ReplaceNested } from './type-helpers';

export { getConnection, getClient, Context } from './activity-interceptors';
export type { ReplaceNested };

export interface FeatureOptions<W extends Workflow, A extends UntypedActivities> {
  /** Additional client configuration, including client-side tracing plugins. */
  clientOptions?: Partial<ClientOptions>;

  runtimeOptions?: RuntimeOptions;

  /**
   * Workflow to execute. This defaults to `import(workflowsPath).workflow` if
   * unset.
   */
  workflow?: W;

  /**
   * Activities to register if any.
   */
  activities?: A;

  /**
   * Path to for WorkerOptions.workflowsPath. Defaults to the feature directory
   * + '/feature.workflow.ts'.
   */
  workflowsPath?: string;

  /**
   * Optional workflow start options for default execute. Some values are
   * defaulted if unset (e.g. task queue and workflow execution timeout).
   */
  workflowStartOptions?: Partial<WorkflowStartOptions<W>>;

  /**
   * Optional worker options to augment worker creation for the feature.
   */
  workerOptions?: Partial<WorkerOptions>;

  /**
   * Override the default data converter
   */
  dataConverter?: DataConverter;

  /**
   * Execute the workflow. If unset, defaults to
   * Runner.executeSingleParameterlessWorkflow.
   */
  execute?: (runner: Runner<W, A>) => Promise<WorkflowHandleWithFirstExecutionRunId<W>>;

  /**
   * Wait on and check the result of the workflow. If unset, defaults to
   * Runner.waitForRunResult.
   */
  checkResult?: (runner: Runner<W, A>, handle: WorkflowHandleWithFirstExecutionRunId<W>) => Promise<void>;

  /**
   * Check the history of the workflow run. TODO(cretz): Unhandled currently
   */
  checkHistory?: (runner: Runner<W, A>, handle: WorkflowHandleWithFirstExecutionRunId<W>) => Promise<void>;

  /**
   * If set, use this instead of the default run function which races the
   * worker run & workflow run.
   */
  alternateRun?: (runner: Runner<W, A>) => Promise<void>;
}

export class Feature<W extends Workflow, A extends UntypedActivities> {
  constructor(readonly options: FeatureOptions<W, A>) {}

  public get activities(): A | UntypedActivities {
    return this.options.activities ?? {};
  }
}

export class FeatureSource {
  static async findAll(absDir: string, origRootDir: string = absDir): Promise<FeatureSource[]> {
    const dirents = await fs.readdir(absDir, { withFileTypes: true });
    const dirs = [];
    for (const dirent of dirents) {
      if (dirent.name === 'feature.js') {
        const relDir = path.relative(origRootDir, absDir).replaceAll(path.sep, '/');
        dirs.push(new FeatureSource(relDir, absDir));
      } else if (dirent.isDirectory()) {
        dirs.push(...(await FeatureSource.findAll(path.join(absDir, dirent.name), origRootDir)));
      }
    }
    return dirs;
  }

  constructor(
    // Relative to features/ root _and_ uses / for platform independence
    readonly relDir: string,
    readonly absDir: string,
  ) {}

  async loadFeature<W extends Workflow, A extends UntypedActivities>(): Promise<Feature<W, A>> {
    return (await import(path.join(this.absDir, 'feature.js'))).feature;
  }
}

export interface RunnerOptions {
  role?: 'all' | 'client' | 'worker';
  address: string;
  namespace: string;
  proxyUrl?: string;
  taskQueue: string;
  tlsConfig?: TLSConfig;
}

export class Runner<W extends Workflow, A extends UntypedActivities> {
  static async create(source: FeatureSource, options: RunnerOptions): Promise<Runner<Workflow, UntypedActivities>> {
    // Load the feature
    const feature = await source.loadFeature();

    // Connect to client
    const connectionOpts: ConnectionOptions = {
      address: options.address,
      tls: options.tlsConfig,
    };
    const connection = await Connection.connect(connectionOpts);
    const client = new Client({
      connection,
      namespace: options.namespace,
      dataConverter: feature.options.dataConverter,
      ...feature.options.clientOptions,
    });

    // Create a connection for the Worker
    const nativeConnectionOpts: NativeConnectionOptions = {
      address: options.address,
      tls: options.tlsConfig,
    };
    // Create and start the worker
    const workflowsPath = feature.options.workflowsPath ?? require.resolve(path.join(source.absDir, 'feature.js'));
    let workerOpts: WorkerOptions = {
      namespace: options.namespace,
      workflowsPath,
      activities: feature.activities,
      taskQueue: options.taskQueue,
      dataConverter: feature.options.dataConverter,
      bundlerOptions: {
        webpackConfigHook(config) {
          return {
            ...config,
            // Map these "unsafe" modules to global variables that will be injected by the interceptor below
            externals: {
              '@temporalio/harness': 'temporalioHarness',
              '@temporalio/client': 'temporalioClient',
              '@temporalio/activity': 'temporalioActivity',
            },
          };
        },
        ignoreModules: ['@grpc/grpc-js'],
      },
      interceptors: {
        activityInbound: [() => new ConnectionInjectorInterceptor(connection, client)],
        workflowModules: [require.resolve('./workflow-globals-injection-interceptors')],
      },
      ...feature.options.workerOptions,
    };
    let runtime: Runtime | undefined;
    let nativeConn: NativeConnection | undefined;
    let worker: Worker | undefined;
    try {
      runtime = Runtime.install({ logger: new DefaultLogger('WARN'), ...feature.options.runtimeOptions });
      nativeConn = await NativeConnection.connect(nativeConnectionOpts);
      workerOpts = { connection: nativeConn, ...workerOpts };
      worker = options.role === 'client' ? undefined : await Worker.create(workerOpts);
    } catch (err) {
      await Promise.allSettled([connection.close(), nativeConn ? nativeConn.close() : runtime?.shutdown()]);
      throw err;
    }
    const workerRunPromise = (async () => {
      if (worker) await worker.run();
    })();
    return new Runner(
      source,
      feature,
      options,
      client,
      connectionOpts,
      nativeConn,
      nativeConnectionOpts,
      worker,
      workerOpts,
      workerRunPromise,
    );
  }

  private constructor(
    readonly source: FeatureSource,
    readonly feature: Feature<W, A>,
    readonly options: RunnerOptions,
    readonly client: Client,
    readonly connectionOpts: ConnectionOptions,
    readonly nativeConnection: NativeConnection,
    readonly nativeConnectionOpts: NativeConnectionOptions,
    private _worker: Worker | undefined,
    readonly workerOpts: WorkerOptions,
    private _workerRunPromise: Promise<void>,
  ) {}

  async run(): Promise<void> {
    if (this.options.role === 'worker') {
      console.log('FEATURE_WORKER_READY');
      return await this._workerRunPromise;
    }
    if (this.options.role === 'client') {
      return await this.runWorkflow();
    }
    if (this.feature.options.alternateRun) {
      return await this.feature.options.alternateRun(this);
    } else {
      // Run the workflow and fail if workflow or worker fails
      return await Promise.race([this._workerRunPromise, this.runWorkflow()]);
    }
  }

  private async runWorkflow() {
    // Start
    console.log(`Executing feature ${this.source.relDir}`);
    let handle;
    if (this.feature.options.execute) {
      handle = await this.feature.options.execute(this);
    } else {
      handle = await this.executeSingleParameterlessWorkflow();
    }
    await this.checkWorkflowResults(handle);
  }

  /**
   * Performs checks for the workflow result / history with overrides if specified in the feature.
   * You don't need to call this unless you're overriding run.
   */
  async checkWorkflowResults(handle: WorkflowHandleWithFirstExecutionRunId): Promise<void> {
    // Result check
    console.log(`Checking result on feature ${this.source.relDir}`);
    if (this.feature.options.checkResult) {
      console.log('Using custom result checker');
      await this.feature.options.checkResult(this, handle);
    } else {
      await this.waitForRunResult(handle);
    }

    // History check
    // TODO(cretz): This
    if (this.feature.options.checkHistory) {
      await this.feature.options.checkHistory(this, handle);
    }
  }

  get worker(): Worker {
    if (!this._worker) throw new IllegalStateError('Worker not started in client-only mode');
    return this._worker;
  }

  get workerRunPromise(): Promise<void> {
    return this._workerRunPromise;
  }

  async restartWorker(): Promise<void> {
    this._worker = await Worker.create(this.workerOpts);
    this._workerRunPromise = (async () => {
      await this.worker.run();
    })();
  }

  async executeSingleParameterlessWorkflow(): Promise<WorkflowHandleWithFirstExecutionRunId> {
    return this.executeParameterlessWorkflow(this.feature.options.workflow ?? 'workflow');
  }

  async executeParameterlessWorkflow(workflow: W | 'workflow'): Promise<WorkflowHandleWithFirstExecutionRunId> {
    const startOptions: WorkflowStartOptions = {
      taskQueue: this.options.taskQueue,
      workflowId: `${this.source.relDir}-${randomUUID()}`,
      workflowExecutionTimeout: 60000,
      ...(this.feature.options.workflowStartOptions ?? {}),
    };
    return await this.client.workflow.start(workflow, startOptions);
  }

  async waitForRunResult<W extends Workflow>(
    run: WorkflowHandleWithFirstExecutionRunId<W>,
  ): Promise<WorkflowResultType<W>> {
    return await run.result();
  }

  async close(): Promise<void> {
    try {
      this._worker?.shutdown();
    } catch (err) {
      if (!(err instanceof IllegalStateError && err.message.includes('Not running'))) {
        throw err;
      }
    }
    try {
      await this._workerRunPromise;
    } finally {
      await Promise.all([this.client.connection.close(), this.nativeConnection.close()]);
    }
  }

  async getHistoryEvents(handle: WorkflowHandle): Promise<proto.temporal.api.history.v1.IHistoryEvent[]> {
    let nextPageToken: Uint8Array | undefined = undefined;
    const history = Array<proto.temporal.api.history.v1.IHistoryEvent>();
    for (;;) {
      const response: proto.temporal.api.workflowservice.v1.GetWorkflowExecutionHistoryResponse =
        await this.client.connection.workflowService.getWorkflowExecutionHistory({
          nextPageToken,
          namespace: this.options.namespace,
          execution: { workflowId: handle.workflowId },
        });
      history.push(...(response.history?.events ?? []));
      if (response.nextPageToken == null || response.nextPageToken.length === 0) break;
      nextPageToken = response.nextPageToken;
    }
    return history;
  }

  async getWorkflowResultPayload(handle: WorkflowHandle): Promise<proto.temporal.api.common.v1.IPayload | void> {
    const events = await this.getHistoryEvents(handle);
    const completedEvent = events.find(
      ({ workflowExecutionCompletedEventAttributes }) => !!workflowExecutionCompletedEventAttributes,
    );
    return completedEvent?.workflowExecutionCompletedEventAttributes?.result?.payloads?.[0];
  }

  async getWorkflowArgumentPayload(handle: WorkflowHandle): Promise<proto.temporal.api.common.v1.IPayload | void> {
    const events = await this.getHistoryEvents(handle);
    const startedEvent = events.find(
      ({ workflowExecutionStartedEventAttributes }) => !!workflowExecutionStartedEventAttributes,
    );
    return startedEvent?.workflowExecutionStartedEventAttributes?.input?.payloads?.[0];
  }
}

export async function retry(fn: () => Promise<boolean>, retries = 3, duration = 1000): Promise<boolean> {
  for (let i = 0; i < retries; i++) {
    if (await fn()) {
      return true;
    }
    await setTimeout(duration);
  }
  return false;
}

export async function waitForEvent(
  getEvents: () => Promise<proto.temporal.api.history.v1.IHistoryEvent[]>,
  predicate: (event: proto.temporal.api.history.v1.IHistoryEvent) => boolean,
  timeout = 30000,
  pollInterval = 100,
): Promise<proto.temporal.api.history.v1.IHistoryEvent> {
  const start = Date.now();

  while (Date.now() - start < timeout) {
    const events = await getEvents();
    const event = events.find(predicate);
    if (event) {
      return event;
    }
    await setTimeout(pollInterval);
  }

  throw new Error(`Event not found within ${timeout}ms`);
}
