"""Regression checks for the standalone installation verifier."""

from unittest.mock import Mock, patch

import pytest
import verify_installation as verify

from remote_agent import AgentConnectionError, CapturedOutput, TLSError

_RECORD = '{"address":"127.0.0.1:1234","pid":42,"started_at":"now"}'


def test_listener_publication() -> None:
    class SharingViolation(PermissionError):
        winerror = 32

    sharing = SharingViolation()
    with (
        patch("time.sleep"),
        patch(
            "pathlib.Path.read_text",
            side_effect=[FileNotFoundError(), sharing, _RECORD],
        ),
    ):
        assert verify._listener(42) == ("127.0.0.1:1234", "now")


def test_linux_requires_cleanup() -> None:
    empty = CapturedOutput(size=0, data=b"", more=False)
    process = Mock(
        state="finished",
        outcome="exited",
        exit_code=0,
        stdout=empty,
        stderr=empty,
        cleanup=None,
    )
    with pytest.raises(RuntimeError, match=r"cleanup|Cleanup"):
        verify._check_result(Mock(), process, b"", b"", containment="cgroup")
    verify._check_result(Mock(), process, b"", b"", containment="job_object")


def test_only_tls_failure_proves_rejection() -> None:
    client = Mock()
    with pytest.raises(RuntimeError):
        verify._expect_rejection(client)
    client.inspect.side_effect = AgentConnectionError("offline")
    with pytest.raises(AgentConnectionError):
        verify._expect_rejection(client)
    client.inspect.side_effect = TLSError("untrusted")
    verify._expect_rejection(client)


def test_listener_wrong_pid() -> None:
    with (
        patch("pathlib.Path.read_text", return_value=_RECORD) as read,
        pytest.raises(RuntimeError, match="PID"),
    ):
        verify._listener(43)
    read.assert_called_once()


class _AccessDenied(PermissionError):
    winerror = 5


@pytest.mark.parametrize("failure", [_AccessDenied(), "{"])
def test_listener_permanent_failure(failure: PermissionError | str) -> None:
    with (
        patch("sys.platform", "win32"),
        patch("pathlib.Path.read_text", side_effect=[failure]) as read,
        pytest.raises((PermissionError, ValueError)),
    ):
        verify._listener(42)
    read.assert_called_once()


def test_windows_open_without_native_error() -> None:
    with (
        patch("sys.platform", "win32"),
        patch("time.sleep"),
        patch("pathlib.Path.read_text", side_effect=[PermissionError(), _RECORD]),
    ):
        assert verify._listener(42) == ("127.0.0.1:1234", "now")


def test_windows_open_stops_at_deadline() -> None:
    with (
        patch("sys.platform", "win32"),
        patch("time.monotonic", side_effect=[0, 15]),
        patch("pathlib.Path.read_text", side_effect=PermissionError) as read,
        pytest.raises(PermissionError),
    ):
        verify._listener(42)
    read.assert_called_once()


def test_windows_client_rejection_requires_a_tls_alert() -> None:
    with patch("sys.platform", "win32"), patch.object(verify, "_client") as factory:
        inspect = factory.return_value.__enter__.return_value.inspect
        inspect.side_effect = [AgentConnectionError("reset"), TLSError("untrusted")]
        verify._reject_foreign_client("127.0.0.1:1234")
        assert factory.call_count == 2
        inspect.side_effect = AgentConnectionError("offline")
        with pytest.raises(AgentConnectionError):
            verify._reject_foreign_client("127.0.0.1:1234")
