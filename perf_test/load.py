#!/usr/bin/env python3
"""Closed-loop HTTP benchmark; uses only the Python standard library."""

import argparse
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from http.client import HTTPConnection, HTTPException
import json
import math
import os
from time import perf_counter
from urllib.parse import urlsplit


def request(client, method, path, *, data=None, token=None):
    headers = {"Authorization": token} if token else {}
    if data is not None:
        headers["Content-Type"] = "application/json"
        data = json.dumps(data).encode()

    client.request(method, "/api/v1" + path, data, headers)
    response = client.getresponse()
    return response.status, response.getheader("Authorization"), response.read()


def prepare(args, client):
    tokens = []
    action = "register" if args.phase == "create" else "login"
    expected_status = 201 if action == "register" else 200
    for owner in range(args.owners):
        credentials = {
            "login": f"perfowner{owner:05d}",
            "password": os.environ["PERF_OWNER_PASSWORD"],
        }
        status, token, _ = request(client, "POST", f"/auth/{action}", data=credentials)
        if status != expected_status or not token or not token.startswith("Bearer "):
            raise RuntimeError(f"{action} failed for owner {owner}, HTTP {status}")
        tokens.append(token)
    return tokens


def run_worker(args, connect, tokens, worker):
    attempts = []
    statuses = Counter()
    response_bytes = 0
    expected_status = 201 if args.phase == "create" else 200
    client = connect()
    try:
        for index in range(worker, args.requests, args.workers):
            token = tokens[index % len(tokens)]
            started = perf_counter()
            try:
                if args.phase == "create":
                    status, _, body = request(
                        client, "POST", "/notebooks", token=token,
                        data={"name": f"Notebook {index:06d}"},
                    )
                else:
                    status, _, body = request(client, "GET", "/notebooks", token=token)
                response_bytes += len(body)
            except (HTTPException, OSError) as exc:
                status = type(exc).__name__
                client.close()  # The next request opens a new connection; no retries.
            attempts.append((perf_counter() - started, status == expected_status))
            statuses[str(status)] += 1
    finally:
        client.close()
    return attempts, statuses, response_bytes


def percentile(sorted_samples, fraction):
    if not sorted_samples:
        return None
    return round(sorted_samples[math.ceil(fraction * len(sorted_samples)) - 1] * 1000, 3)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("phase", choices=("create", "read"))
    parser.add_argument("--url", required=True, help="HTTP origin of the isolated benchmark")
    parser.add_argument("--requests", type=int, required=True)
    parser.add_argument("--owners", type=int, required=True)
    parser.add_argument("--workers", type=int, required=True)
    args = parser.parse_args()
    base = urlsplit(args.url)
    if base.scheme != "http" or not base.hostname or base.path not in ("", "/"):
        parser.error("--url must be an HTTP origin")
    if min(args.requests, args.owners, args.workers) < 1:
        parser.error("requests, owners and workers must be positive")

    def connect():
        return HTTPConnection(base.hostname, base.port, timeout=15)

    client = connect()
    try:
        tokens = prepare(args, client)
        if args.phase == "read":
            for token in tokens:
                status, _, body = request(client, "GET", "/notebooks", token=token)
                if status != 200 or not json.loads(body):
                    raise RuntimeError(f"warmup list failed, HTTP {status}")
    finally:
        client.close()

    statuses = Counter()
    successful = []
    response_bytes = 0
    with ThreadPoolExecutor(max_workers=args.workers) as pool:
        started = perf_counter()
        futures = [
            pool.submit(run_worker, args, connect, tokens, worker)
            for worker in range(args.workers)
        ]
        for future in futures:
            samples, worker_statuses, worker_bytes = future.result()
            successful.extend(elapsed for elapsed, ok in samples if ok)
            statuses.update(worker_statuses)
            response_bytes += worker_bytes
        duration = perf_counter() - started

    successful.sort()
    errors = args.requests - len(successful)
    print(json.dumps({
        "phase": args.phase,
        "requests": args.requests,
        "owners": args.owners,
        "workers": args.workers,
        "wall_seconds": round(duration, 3),
        "status_counts": dict(sorted(statuses.items())),
        "errors": errors,
        "successful_rps": round(len(successful) / duration, 3),
        "p50_ms": percentile(successful, .50),
        "p95_ms": percentile(successful, .95),
        "p99_ms": percentile(successful, .99),
        "response_body_bytes": response_bytes,
    }, indent=2))
    raise SystemExit(bool(errors))


if __name__ == "__main__":
    main()
