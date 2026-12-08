# 0035. Limits on connections

- **Status:** accepted
- **Date:** 2026-12-07

## Context
The agent listens for connections
([ADR 0001](0001-agent-listens-for-inbound-connections.md)). Its HTTP server
had one limit: a connection had ten seconds to send its request headers.
Everything after that could last for ever (defect F11 of the review after
M3):

- A connection that a client kept open and no longer used stayed open.
- An upload that stopped arriving kept its request, its connection and its
  temporary file for as long as the client kept the connection.
- A download, an archive or a followed file whose client stopped reading
  kept its request and its open file in the same way.

None of this needs an attacker. A controller that hangs, is suspended or
loses its network without closing its connections does all three.

Nothing limited how many connections were open at a time either. Each one
costs the agent memory and a file descriptor, and a download, an upload or a
follow costs an open file as well. A client that opens connections in a loop
by mistake could use up what the operating system gives the agent, and with
it what the programs under test on the same machine need.

Two kinds of request are long on purpose and must stay possible: a transfer
of any size, and a request that waits, which is a wait for a process
([ADR 0016](0016-waiting-for-completion.md)) or a follow that has nothing to
deliver ([ADR 0033](0033-following-files.md)). A limit on the length of a
whole request or response would end both.

## Decision
**An idle connection is closed.** A connection on which no request is in
progress is closed after `connections.idle_timeout_seconds`, 120 by default.

**A transfer that stalls is ended.** While the agent is waiting for bytes of
a request body, or waiting for the client to take bytes of a response, the
wait is limited to `connections.stall_timeout_seconds`, 60 by default. The
limit starts again whenever bytes move.

- It limits a pending read or write and nothing else. A request that waits
  for a process, and a follow with nothing to send, have no read or write
  pending and last as long as they do today.
- A request body that stalls is answered with status 408 and the code
  `request_timeout`, and the connection is closed. Nothing is written or
  started. A client that is only slow can still read the answer.
- A response that stalls is cut: the connection is closed, which a client
  sees as a response that broke off. It resumes as after any broken
  connection, by offset or by cursor.
- The agent writes a line to its log when a stall ends a request.

Both values are settings, whole numbers of seconds from 1 to 86400. There is
no value that turns a limit off.

The ten seconds for the request headers stay as they are and are not a
setting.

**At most `connections.max_open` connections are open at a time**, 256 by
default. A whole number from 1 to 65536.

- A connection counts from the moment the agent accepts it until it is
  closed, whatever it is doing: idle, in a transfer, in a wait or in a
  follow.
- At the limit the agent accepts no further connection until one is closed.
  A client that connects meanwhile is not refused. The operating system
  holds its connection in the queue of the listening socket, and the agent
  serves it when its turn comes. Such a client sees a request that takes
  longer to be answered.
- The agent writes a warning to its log when it reaches the limit, and no
  more than one a minute while it stays there.
- A wait and a follow each hold one connection for as long as they last, so
  the limit is also the limit on how many of them there are.

## Alternatives considered
- **A limit on a whole request and a whole response**, which is what the
  server's own read and write timeouts are. It cannot be set to a value that
  lets a large crash dump through on a slow link and still ends a stalled
  upload in reasonable time, and it would end every wait and every follow.
- **Fixed values in the code.** A test farm with slow links needs to raise
  them, and the acceptance suite needs to lower them: it cannot wait a
  minute for each case.
- **Answering a stalled body with status 400 and `invalid_request`**, as a
  body that was cut short is answered. A client could not tell that it was
  too slow from a request that is wrong, and the first can be tried again.
- **A value of 0 for no limit.** It would bring the defect back by
  configuration. A day is long enough for any link.
- **Sending something on a quiet response so that a stalled client always
  shows.** A follow of several files does this already
  ([ADR 0033](0033-following-files.md)). A followed file and captured output
  are plain bytes and have no place for it. The operating system's
  keep-alive probes find a client that is gone; a client that is there and
  does not read shows as soon as there is something to send.

- **Refusing a connection beyond the limit**, by closing it at once or with
  status 503. The client would learn sooner that the agent is busy. It would
  also have to try again by itself, and a short burst of connections, which
  waiting absorbs without anyone noticing, would turn into failures.
- **No limit, and leaving it to the operating system's limit on open
  files.** When that is reached, the agent can also no longer open a log
  file, a record or a file that a client asks for, and what fails first is a
  matter of chance.
- **Limits of their own on waits and on follows.** While each holds a
  connection, the limit on connections covers both, and one number is easier
  to reason about than three.
- **Closing the connection that has been idle longest to make room.** It
  would serve a new client sooner at the cost of one that may be about to
  send its next request. The idle limit already closes such connections.

## Consequences
- A client that keeps connections for reuse must be ready for the agent to
  close an idle one. Client libraries do this by themselves; the usual
  advice is an idle limit on the client below the agent's.
- A client that is suspended for longer than the stall limit in the middle
  of a transfer loses that transfer and resumes it.
- A quiet followed file or captured output whose client has stopped reading
  is not noticed until there are bytes to send. It holds a connection and an
  open file until then.
- The limits are enforced per read and per write, so the agent sets a
  deadline on the connection for each. The cost is small beside the read or
  write itself.
- `408` and `request_timeout` are new. A client that knows neither treats
  the answer as any other refusal.
- At the limit on open connections every new request waits, `GET /v1/agent`
  included. From outside, an agent at the limit looks like one that does not
  answer; the warning in its log tells the two apart. A client that keeps
  far fewer connections than the limit never meets it.
- A client that is gone without closing its connections keeps their places
  until the idle limit, the stall limit or the operating system's keep-alive
  probes end them. A quiet follow from such a client keeps its place for the
  longest: until the probes give up.
- The default leaves room under the usual limits on open files. A
  connection takes one descriptor, and a transfer or a follow one or a few
  more for the files it has open. A much higher value has to fit the limit
  that the operating system gives the agent.
- How many connections wait in the operating system's queue, and what
  happens to one that finds the queue full, is up to the operating system.
- The limit counts connections, and bounds requests only while a connection
  carries one request at a time. That holds for HTTP/1.1, which is what the
  agent speaks. If HTTP/2 comes with mutual TLS, one connection can carry
  many requests at once, and the limit has to be looked at again (Q70).
