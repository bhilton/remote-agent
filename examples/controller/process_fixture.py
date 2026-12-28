"""Process responses shared by the example's scripted HTTP peers."""


def record(state: str = "finished", **fields: object) -> dict[str, object]:
    """Build a valid record for each lifecycle state before applying test overrides."""
    timestamp = "2026-12-14T10:00:00Z"
    result: dict[str, object] = {
        "id": "process",
        "request_id": "request",
        "state": state,
        "accepted_at": timestamp,
        "argv": ["program"],
        "labels": {},
        "capture": {"stdout": "file", "stderr": "file"},
        "stdout": {"size": 0},
        "stderr": {"size": 0},
        "grace_seconds": 5,
        "leftover_children": "stop",
        "leftover_children_stopped": 0,
    }
    if state != "accepted":
        result.update(started_at=timestamp, pid=123)
    if state == "finished":
        result.update(finished_at=timestamp, outcome="exited")
        if fields.get("outcome", "exited") == "exited":
            result["exit_code"] = 0
    return result | fields
