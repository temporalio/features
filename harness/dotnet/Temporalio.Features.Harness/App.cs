namespace Temporalio.Features.Harness;

using System.CommandLine;
using System.CommandLine.Invocation;
using Temporalio.Client;

/// <summary>
/// Main application that can parse args and run command.
/// </summary>
public static class App
{
    private static readonly Option<string> serverOption = new(
        name: "--server",
        description: "The host:port of the server")
    { IsRequired = true };

    private static readonly Option<string> namespaceOption = new(
        name: "--namespace",
        description: "The namespace to use")
    { IsRequired = true };

    private static readonly Option<FileInfo?> clientCertPathOption = new(
        name: "--client-cert-path",
        description: "Path to a client certificate for TLS");

    private static readonly Option<FileInfo?> clientKeyPathOption = new(
        name: "--client-key-path",
        description: "Path to a client key for TLS");

    private static readonly Option<FileInfo?> caCertPathOption = new(
        name: "--ca-cert-path",
        description: "Path to a CA certificate for server verification");

    private static readonly Option<string?> httpProxyUrlOption = new(
        name: "--http-proxy-url",
        description: "HTTP proxy URL");

    private static readonly Option<string?> tlsServerNameOption = new(
        name: "--tls-server-name",
        description: "TLS server name to use for verification");

    private static readonly Option<string> roleOption = new(
        name: "--role",
        getDefaultValue: () => "all",
        description: "Run all, client, or worker portions of a feature");

    private static readonly Argument<
        List<(string Dir, string TaskQueue, string? NexusEndpoint)>> featuresArgument = new(
        name: "features",
        parse: result => result.Tokens.Select(token =>
        {
            var pieces = token.Value.Split(':', 3);
            if (pieces.Length < 2)
            {
                throw new ArgumentException("Feature must be dir + ':' + task queue");
            }

            return (pieces[0], pieces[1], pieces.Length == 3 ? pieces[2] : null);
        }).ToList(),
        description: "Features as dir + ':' + task queue + optional ':' + Nexus endpoint")
    { Arity = ArgumentArity.OneOrMore };

    /// <summary>
    /// Run this harness with the given args.
    /// </summary>
    /// <param name="args">CLI args.</param>
    /// <returns>Task with the process exit code. This is non-zero if the command
    /// handler throws (e.g. the SDK fails to load), so callers should return it
    /// as the process exit code.</returns>
    public static Task<int> RunAsync(string[] args) => CreateCommand().InvokeAsync(args);

    private static Command CreateCommand()
    {
        var cmd = new RootCommand(".NET features harness");
        cmd.AddOption(serverOption);
        cmd.AddOption(namespaceOption);
        cmd.AddOption(clientCertPathOption);
        cmd.AddOption(clientKeyPathOption);
        cmd.AddOption(caCertPathOption);
        cmd.AddOption(httpProxyUrlOption);
        cmd.AddOption(tlsServerNameOption);
        cmd.AddOption(roleOption);
        cmd.AddArgument(featuresArgument);
        cmd.SetHandler(RunCommandAsync);
        return cmd;
    }

    private static async Task RunCommandAsync(InvocationContext ctx)
    {
        var role = ctx.ParseResult.GetValueForOption(roleOption)!;
        if (role is not ("all" or "client" or "worker"))
        {
            throw new ArgumentException("--role must be all, client, or worker");
        }
        // Create logger factory
        using var loggerFactory = LoggerFactory.Create(builder => builder.AddSimpleConsole(
            options =>
            {
                options.IncludeScopes = true;
                options.SingleLine = true;
                options.TimestampFormat = "HH:mm:ss ";
            }));
        var logger = loggerFactory.CreateLogger(typeof(App));

        // Connect a client
        var tlsServerName = ctx.ParseResult.GetValueForOption(tlsServerNameOption);
        TlsOptions? tlsOptions = null;
        if (ctx.ParseResult.GetValueForOption(clientCertPathOption) is { } certPath)
        {
            tlsOptions = new()
            {
                ClientCert = File.ReadAllBytes(certPath.FullName),
                ClientPrivateKey = File.ReadAllBytes(
                    ctx.ParseResult.GetValueForOption(clientKeyPathOption)?.FullName ??
                    throw new ArgumentException("Missing key with cert"))
            };
            if (ctx.ParseResult.GetValueForOption(caCertPathOption) is { } caCertPath)
            {
                tlsOptions.ServerRootCACert = File.ReadAllBytes(caCertPath.FullName);
            }
            if (!string.IsNullOrEmpty(tlsServerName))
            {
                tlsOptions.Domain = tlsServerName;
            }
        }

        var clientOptions =
            new TemporalClientConnectOptions(ctx.ParseResult.GetValueForOption(serverOption)!)
            {
                Namespace = ctx.ParseResult.GetValueForOption(namespaceOption)!,
                Tls = tlsOptions
            };

        // Go over each feature, calling the runner for it
        var failures = new List<string>();
        foreach (var (dir, taskQueue, nexusEndpoint) in
            ctx.ParseResult.GetValueForArgument(featuresArgument))
        {
            var feature =
                PreparedFeature.AllFeatures.SingleOrDefault(feature => feature.Dir == dir) ??
                throw new InvalidOperationException($"Unable to find feature for dir {dir}");
            try
            {
                await new Runner(
                    clientOptions,
                    taskQueue,
                    nexusEndpoint,
                    feature,
                    loggerFactory,
                    ctx.ParseResult.GetValueForOption(httpProxyUrlOption)
                ).RunAsync(ctx.GetCancellationToken(), role);
            }
            catch (TestSkippedException e)
            {
                logger.LogInformation("Feature {Feature} skipped: {Reason}", feature.Dir,
                    e.Message);
            }
            catch (Exception e)
            {
                logger.LogError(e, "Feature {Feature} failed", feature.Dir);
                failures.Add(feature.Dir);
            }
        }

        if (failures.Count > 0)
        {
            ctx.ExitCode = 1;
            logger.LogError(
                "{FailureCount} feature(s) failed: {Features}",
                failures.Count,
                string.Join(", ", failures));
        }
        else
        {
            logger.LogInformation("All features passed");
        }
    }
}
