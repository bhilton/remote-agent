"""Check what a controller can infer from a single submission attempt."""

import gzip
import http.client
from io import BytesIO
from unittest.mock import MagicMock, patch

import pytest
from urllib3 import HTTPResponse

import remote_agent
from remote_agent import Client, ProtocolError, RemoteAgentError, StartRequest


def _response(
    status: int, body: bytes, framing: str = "Transfer-Encoding: chunked"
) -> HTTPResponse:
    sock = MagicMock()
    sock.makefile.return_value = BytesIO(
        f"HTTP/1.1 {status} Test\r\n{framing}\r\n\r\n".encode() + body
    )
    raw = http.client.HTTPResponse(sock, method="POST")
    raw.begin()
    return HTTPResponse(
        body=raw,
        headers=dict(raw.getheaders()),
        status=status,
        original_response=raw,
        preload_content=False,
    )


@pytest.mark.parametrize(
    ("status", "chunks", "expected"),
    [
        (201, b"5\r\n{", remote_agent.TransientTransportError),
        (200, b"1\r\n{\r\n", remote_agent.TransientTransportError),
        (201, b"GARBAGE\r\n", ProtocolError),
        (201, b"1\r\n{\r\n0\r\n\r\n", ProtocolError),
        (409, b"5\r\n{", ProtocolError),
        (503, b"5\r\n{", ProtocolError),
        (302, b"5\r\n{", ProtocolError),
    ],
)
def test_interrupted_submission(
    client: Client,
    send: MagicMock,
    status: int,
    chunks: bytes,
    expected: type[RemoteAgentError],
) -> None:
    """Real HTTP parsing must distinguish loss from a bad chunk or known error."""
    response = _response(status, chunks)
    send.return_value = response
    request = StartRequest(
        request_id="command", expected_instance_id="instance", argv=["program"]
    )
    with pytest.raises(expected) as error:
        client.processes.start(request)
    send.assert_called_once()
    assert response.closed
    if status >= 300:
        assert str(status) in str(error.value)


def test_truncated_json(client: Client, send: MagicMock) -> None:
    """Even complete JSON cannot resolve a reply shorter than promised."""
    send.return_value = _response(200, b"{}", "Content-Length: 4")
    with pytest.raises(remote_agent.TransientTransportError):
        client.inspect()


def test_chunk_budget(client: Client, send: MagicMock) -> None:
    """Apply the bound to the whole document and stop before a huge chunk ends."""
    document = b'{"os":"linux","arch":"arm64","version":"1"}'
    prefix = (
        b"1\r\n{\r\n" + f"{len(document) - 1:x}\r\n".encode() + document[1:] + b"\r\n"
    )
    oversized = _response(200, prefix + b"10000000\r\n" + b" " * 65536)
    send.side_effect = [_response(200, prefix + b"0\r\n\r\n"), oversized]
    with (
        patch("remote_agent._transport._MAX_JSON", len(document)),
        patch.object(oversized, "read_chunked", wraps=oversized.read_chunked) as read,
    ):
        assert client.inspect().version == "1"
        with pytest.raises(ProtocolError, match="exceeds"):
            client.inspect()
        read.assert_called_once()
        assert 0 < read.call_args.args[0] <= len(document) + 1


@pytest.mark.parametrize("body", [b"?", b'{"error":{"code":"busy","message":"later"}}'])
@pytest.mark.parametrize("output", [False, True])
def test_failed_cleanup(
    client: Client, send: MagicMock, body: bytes, output: bool
) -> None:
    """A broken socket during close cannot undo an HTTP refusal."""
    response = HTTPResponse(body=BytesIO(body), status=503, preload_content=False)
    send.return_value = response
    expected = ProtocolError if body == b"?" else remote_agent.AgentError
    with (
        patch.object(response, "close", side_effect=ConnectionResetError),
        pytest.raises(expected, match="503"),
    ):
        if output:
            client.processes.stdout("p")
        else:
            client.inspect()


def test_chunked_gzip_error(client: Client, send: MagicMock) -> None:
    """Decode a compressed refusal before checking its structured error."""
    body = gzip.compress(b'{"error":{"code":"busy","message":"later"}}')
    send.return_value = _response(
        503,
        f"{len(body):x}\r\n".encode() + body + b"\r\n0\r\n\r\n",
        "Transfer-Encoding: chunked\r\nContent-Encoding: gzip",
    )
    with pytest.raises(remote_agent.AgentError) as error:
        client.inspect()
    assert (error.value.status, error.value.code) == (503, "busy")


@pytest.mark.parametrize("encoding", ["", "\r\nContent-Encoding: identity"])
def test_partial_chunk_over_limit(
    client: Client, send: MagicMock, encoding: str
) -> None:
    """The last unencoded bytes can prove oversize even when the chunk is short."""
    send.return_value = _response(
        200, b"3\r\n123\r\n1000000\r\n456", "Transfer-Encoding: chunked" + encoding
    )
    with (
        patch("remote_agent._transport._MAX_JSON", 3),
        pytest.raises(ProtocolError, match="exceeds"),
    ):
        client.inspect()


def test_partial_gzip_trailer(client: Client, send: MagicMock) -> None:
    """Compressed trailer bytes cannot prove the decoded document is oversized."""
    body = gzip.compress(b"{} ")
    prefix = body[:-8]
    send.return_value = _response(
        200,
        f"{len(prefix):x}\r\n".encode() + prefix + b"\r\n8\r\n" + body[-8:-5],
        "Transfer-Encoding: chunked\r\nContent-Encoding: gzip",
    )
    with (
        patch("remote_agent._transport._MAX_JSON", 3),
        pytest.raises(remote_agent.TransientTransportError),
    ):
        client.inspect()
