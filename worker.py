"""Lose a real start response or measure one read-only replacement worker."""

import json
import os
import sys
from pathlib import Path
from time import monotonic, sleep

from remote_agent import RemoteAgentError, StartRequest
from triallib import connect
from urllib3 import HTTPSConnectionPool

sys.path.insert(0, str(Path(__file__).parent / "examples/workload"))
from supervision import _recover_start

mode, url, directory, budget = sys.argv[1:]
root = Path(directory)
request = StartRequest(**json.loads((root / "request.json").read_bytes()))
stats = dict(pages=0, bytes=0, inspect_bytes=0, records=0, hits=[])
send = HTTPSConnectionPool.urlopen
decode = json.loads


def _send(pool, method, path, **kwargs):
    # Close before sending so even an externally killed worker leaves evidence.
    with (root / "methods").open("a") as log:
        print(method, path, file=log)
    if mode == "find" and method != "GET":
        raise AssertionError("finder attempted a write")
    response = send(pool, method, path, **kwargs)
    if mode == "submit":
        assert (method, path, response.status) == ("POST", "/v1/processes", 201)
        assert kwargs["preload_content"] is False
        os._exit(23)
    if path.startswith("/v1/processes?") and (root / "delay").exists():
        (root / "blocked").touch()
        sleep(10)
    return response


def _decode(text, *args, **kwargs):
    # The wheel decodes the complete JSON for both chunked and fixed responses.
    data = decode(text, *args, **kwargs)
    if isinstance(data, dict) and "processes" in data:
        stats["pages"] += 1
        stats["bytes"] += len(text.encode())
        stats["records"] += len(data["processes"])
        for record in data["processes"]:
            if record.get("request_id") == request.request_id:
                stats["hits"].append(stats["pages"])
    elif isinstance(data, dict) and "instance_id" in data:
        stats["inspect_bytes"] += len(text.encode())
    return data


HTTPSConnectionPool.urlopen = _send
with connect(url) as client:
    if mode == "submit":
        client.processes.start(request)
        raise AssertionError("unexpected return from start")
    assert mode == "find"
    json.loads = _decode
    complete = client.inspect().request_index_complete
    # Run the scan even on a damaged index to expose hidden duplicates.
    try:
        raw = _recover_start(client, request, monotonic() + float(budget)).id
    except RemoteAgentError as exc:
        raw, found = str(exc), None
    else:
        found = raw if complete is True else None
    print(json.dumps(dict(stats, complete=complete, raw=raw, found=found)))
