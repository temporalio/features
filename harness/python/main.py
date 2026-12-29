import argparse
import asyncio
import importlib
import json
import logging
from pathlib import Path
from typing import List, cast
from urllib.parse import urlsplit

from temporalio.service import TLSConfig

from harness.python.feature import Runner, SkipFeatureException, features

logger = logging.getLogger(__name__)


async def run():
    # Parse args
    parser = argparse.ArgumentParser()
    parser.add_argument("--server", help="The host:port of the server", required=True)
    parser.add_argument("--namespace", help="The namespace to use", required=True)
    parser.add_argument(
        "--client-cert-path", help="Path to a client certificate for TLS"
    )
    parser.add_argument("--client-key-path", help="Path to a client key for TLS")
    parser.add_argument(
        "--ca-cert-path", help="Path to a CA certificate for server verification"
    )
    parser.add_argument("--log-level", help="Log level", default="WARNING")
    parser.add_argument("--role", choices=["client", "worker"])
    parser.add_argument("--http-proxy-url", help="HTTP proxy URL")
    parser.add_argument("--summary-uri", help="Where to stream the test summary JSONL")
    parser.add_argument(
        "--tls-server-name", help="TLS server name to use for verification (optional)"
    )
    parser.add_argument(
        "features",
        help="Features as dir + ':' + task queue + optional ':' + Nexus endpoint",
        nargs="+",
    )
    args = parser.parse_args()

    tls_config = None
    if args.client_cert_path:
        if not args.client_key_path:
            raise ValueError("Client cert specified, but not client key!")

        with open(args.client_cert_path, "rb") as f:
            client_cert = f.read()
        with open(args.client_key_path, "rb") as f:
            client_key = f.read()

        tls_kwargs = {"client_cert": client_cert, "client_private_key": client_key}
        if args.ca_cert_path:
            with open(args.ca_cert_path, "rb") as f:
                tls_kwargs["server_root_ca_cert"] = f.read()
        if args.tls_server_name:
            tls_kwargs["domain"] = args.tls_server_name
        tls_config = TLSConfig(**tls_kwargs)
    elif args.client_key_path and not args.client_cert_path:
        raise ValueError("Client key specified, but not client cert!")

    # Configure logging
    logging.basicConfig(level=getattr(logging, args.log_level.upper()))

    # Collect all feature paths
    root_dir = Path(__file__, "../../../features").resolve()
    rel_dirs = sorted(
        v.relative_to(root_dir).parent.as_posix()
        for v in root_dir.glob("**/feature.py")
    )

    summary = None
    if args.role is None and args.summary_uri:
        uri = urlsplit(args.summary_uri)
        if uri.scheme != "tcp" or not uri.hostname or not uri.port:
            raise ValueError("Summary URI must be tcp://host:port")
        _, summary = await asyncio.open_connection(uri.hostname, uri.port)
    try:
        await run_features(args, tls_config, rel_dirs, summary)
    finally:
        if summary is not None:
            summary.close()
            await summary.wait_closed()


async def run_features(
    args: argparse.Namespace,
    tls_config: TLSConfig | None,
    rel_dirs: list[str],
    summary: asyncio.StreamWriter | None,
) -> None:
    failed_features = []
    for rel_dir_and_task_queue in cast(List[str], args.features):
        # Features that request Nexus include a pre-created endpoint after the task queue.
        pieces = rel_dir_and_task_queue.split(":", 2)
        if len(pieces) < 2:
            raise ValueError(
                f"Feature argument is missing its task queue: {rel_dir_and_task_queue}"
            )
        rel_dir, task_queue = pieces[:2]
        nexus_endpoint = pieces[2] if len(pieces) == 3 else None
        outcome, message = "PASSED", ""
        try:
            if rel_dir not in rel_dirs:
                raise ValueError(f"Cannot find feature file in {rel_dir}")
            module = "features." + ".".join(rel_dir.split("/") + ["feature"])
            importlib.import_module(module)
            if rel_dir not in features:
                raise ValueError(f"Cannot find registered feature for {rel_dir}")
            await Runner(
                address=args.server,
                namespace=args.namespace,
                task_queue=task_queue,
                nexus_endpoint=nexus_endpoint,
                feature=features[rel_dir],
                tls_config=tls_config,
                http_proxy_url=args.http_proxy_url if args.http_proxy_url else None,
                role=args.role,
            ).run()
        except SkipFeatureException as exc:
            outcome, message = "SKIPPED", str(exc)
            logger.info("Skipping feature %s because %s", rel_dir, exc)
        except Exception as exc:
            outcome, message = "FAILED", str(exc)
            logger.exception("Feature %s failed", rel_dir)
            failed_features.append(rel_dir)
        if summary is not None:
            entry = {"name": rel_dir, "outcome": outcome, "message": message}
            summary.write((json.dumps(entry) + "\n").encode("utf-8"))
            await summary.drain()

    if failed_features:
        raise RuntimeError(
            f"{len(failed_features)} feature(s) failed:\n" + "\n".join(failed_features)
        )
    logger.info("All features passed")


if __name__ == "__main__":
    asyncio.run(run())
