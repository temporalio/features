namespace Temporalio.Features.Harness.Tests;

using System.Net;
using System.Net.Sockets;
using System.Text.Json;
using Xunit;

public class SummaryTests
{
    [Fact]
    public async Task AppStreamsFailuresAndClosesSummary()
    {
        using var listener = new TcpListener(IPAddress.Loopback, 0);
        listener.Start();
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(10));
        var run = App.RunAsync(new[]
        {
            "--server", "localhost:7233",
            "--namespace", "default",
            "--summary-uri", $"tcp://{listener.LocalEndpoint}",
            "missing/first:queue",
            "missing/second:queue",
        });

        using var connection = await listener.AcceptTcpClientAsync(timeout.Token);
        using var reader = new StreamReader(connection.GetStream());
        foreach (var name in new[] { "missing/first", "missing/second" })
        {
            var line = await reader.ReadLineAsync(timeout.Token);
            Assert.NotNull(line);
            using var entry = JsonDocument.Parse(line);
            Assert.Equal(name, entry.RootElement.GetProperty("name").GetString());
            Assert.Equal("FAILED", entry.RootElement.GetProperty("outcome").GetString());
            Assert.Contains(name, entry.RootElement.GetProperty("message").GetString());
        }
        Assert.Null(await reader.ReadLineAsync(timeout.Token));
        Assert.Equal(1, await run.WaitAsync(timeout.Token));
    }
}
