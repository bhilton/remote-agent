"""Request two simulated transitions from a single live process."""

import json
from pathlib import Path
import sys
from time import monotonic, sleep

root = Path(sys.argv[1])
control = root / "control"
control.mkdir()


def await_file(path):
    """Consume only a timely marker for the pending step."""
    end = monotonic() + 10
    while not path.is_file():
        if monotonic() >= end:
            raise TimeoutError(path.name)
        sleep(0.01)
    if monotonic() >= end or path.read_bytes():
        raise ValueError(path.name)


for name, kind, seconds in [("first", "sleep", 4), ("second", "hibernate", 2)]:
    request = json.dumps([root.name, name, kind, seconds])
    tmp = root / "pending"
    tmp.write_text(request)
    tmp.rename(root / (name + ".request"))
    await_file(control / (name + ".ack"))
    # The host injects the outage after observing this single consumption.
    with (root / "actions").open("a") as log:
        print(request, file=log)
    await_file(root / (name + ".resume"))
