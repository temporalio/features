import * as path from 'path';
import * as fs from 'fs';
import { createConnection, Socket } from 'node:net';
import { finished } from 'node:stream/promises';
import { Command } from 'commander';
import { Runtime, DefaultLogger } from '@temporalio/worker';
import pkg from '@temporalio/worker/internal/pkg';
import { TLSConfig } from '@temporalio/client';
import { FeatureSource, Runner, SkipFeatureError } from './harness';

function openSummary(value: string): Promise<Socket> {
  const uri = new URL(value);
  if (uri.protocol !== 'tcp:' || !uri.hostname || !Number(uri.port)) {
    throw new Error('Summary URI must be tcp://host:port');
  }
  const socket = createConnection({ host: uri.hostname.replace(/^\[|\]$/g, ''), port: Number(uri.port) });
  return new Promise((resolve, reject) => {
    socket.once('error', reject);
    socket.once('connect', () => resolve(socket));
  });
}

async function run() {
  const program = new Command();
  program
    .requiredOption('--server <address>', 'The host:port of the server')
    .requiredOption('--namespace <namespace>', 'The namespace to use')
    .option('--client-cert-path <clientCertPath>', 'Path to a client certificate for TLS')
    .option('--client-key-path <clientKeyPath>', 'Path to a client key for TLS')
    .option('--ca-cert-path <caCertPath>', 'Path to a CA certificate for server verification')
    .option('--http-proxy-url <httpProxyUrl>', 'HTTP proxy URL')
    .option('--tls-server-name <tlsServerName>', 'TLS server name to use for verification')
    .option('--summary-uri <uri>', 'Where to stream the test summary JSONL')
    .option('--role <role>', 'Run all, client, or worker portions of a feature', 'all')
    .argument('<features...>', 'Features as dir + ":" + task queue');

  const opts = program.parse(process.argv).opts<{
    server: string;
    namespace: string;
    clientCertPath: string;
    clientKeyPath: string;
    caCertPath: string;
    httpProxyUrl: string;
    tlsServerName: string;
    summaryUri?: string;
    role: 'all' | 'client' | 'worker';
    featureAndTaskQueues: string[];
  }>();
  opts.featureAndTaskQueues = program.args;
  if (!['all', 'client', 'worker'].includes(opts.role)) {
    throw new Error('--role must be all, client, or worker');
  }

  console.log('Running TypeScript SDK version ' + pkg.version, 'against', opts.server);

  Runtime.install({ logger: new DefaultLogger('WARN') });

  // Collect all feature sources
  const featureRootDir = path.join(__dirname, '../../features');
  const sources = await FeatureSource.findAll(featureRootDir);

  // Load TLS certs if specified
  let tlsConfig: TLSConfig | undefined;
  if (opts.clientCertPath) {
    if (!opts.clientKeyPath) {
      throw new Error('Client cert path specified but no key path!');
    }
    const crt = new Uint8Array(fs.readFileSync(opts.clientCertPath));
    const key = new Uint8Array(fs.readFileSync(opts.clientKeyPath));
    tlsConfig = {
      clientCertPair: {
        crt,
        key,
      },
    };
    if (opts.caCertPath) {
      tlsConfig.serverRootCACertificate = new Uint8Array(fs.readFileSync(opts.caCertPath));
    }
    if (opts.tlsServerName) {
      tlsConfig.serverNameOverride = opts.tlsServerName;
    }
  } else if (opts.clientKeyPath && !opts.clientCertPath) {
    throw new Error('Client key path specified but no cert path!');
  }

  // Run each
  // TODO(cretz): Concurrent with log capturing
  let failureCount = 0;
  let failedFeaturesStr = '';
  const summary = opts.role === 'all' && opts.summaryUri ? await openSummary(opts.summaryUri) : undefined;
  const summaryFinished = summary && finished(summary, { readable: false });
  // The socket can fail while the feature is still running.
  void summaryFinished?.catch(() => {});
  try {
    for (const featureAndTaskQueue of opts.featureAndTaskQueues) {
      const [featureDir, taskQueueFromOpt] = featureAndTaskQueue.split(':');
      const taskQueue = taskQueueFromOpt ?? featureDir;

      let runner;
      let outcome = 'PASSED';
      let message = '';
      let cleanupFailure: { error: unknown } | undefined;
      try {
        // Find the source
        const source = sources.find((s) => s.relDir === featureDir);
        if (!source) {
          // noinspection ExceptionCaughtLocallyJS
          throw new Error(`feature ${featureDir} not found`);
        }

        // Run
        console.debug(`Running feature ${featureDir}`);
        runner = await Runner.create(source, {
          address: opts.server,
          namespace: opts.namespace,
          proxyUrl: opts.httpProxyUrl,
          taskQueue,
          tlsConfig,
          role: opts.role,
        });
        await runner.run();
      } catch (err) {
        if (err instanceof SkipFeatureError) {
          outcome = 'SKIPPED';
          message = err.message;
          console.info(`Feature ${featureDir} skipped: ${message}`);
        } else {
          outcome = 'FAILED';
          message = err instanceof Error ? err.message : String(err);
          const errstr = `Feature ${featureDir} failed with ${err}`;
          failedFeaturesStr += errstr + '\n';
          console.error(errstr, err instanceof Error ? err.stack : undefined);
          failureCount++;
        }
      } finally {
        try {
          await runner?.close();
        } catch (err) {
          cleanupFailure = { error: err };
          if (outcome !== 'FAILED') {
            outcome = 'FAILED';
            message = err instanceof Error ? err.message : String(err);
          }
        }
      }
      if (summary) {
        const line = JSON.stringify({ name: featureDir, outcome, message }) + '\n';
        await new Promise<void>((resolve, reject) => {
          summary.write(line, (err) => (err ? reject(err) : resolve()));
        });
      }
      if (cleanupFailure) {
        throw cleanupFailure.error;
      }
    }
  } finally {
    summary?.end();
    await summaryFinished;
  }

  if (failureCount > 0) {
    throw new Error(`${failureCount} feature(s) failed: \n${failedFeaturesStr}`);
  }
}

run().catch((err) => {
  console.error(err);
  process.exit(1);
});
