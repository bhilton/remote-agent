# 0034. Requests from a browser are refused

- **Status:** accepted
- **Date:** 2026-12-07

## Context
In developer mode the agent serves without authentication
([ADR 0002](0002-secure-by-default-with-developer-mode.md)). That record
treats the loopback address as enough: only programs on the same machine can
connect. A browser is such a program, and it connects on behalf of any page
it has open.

A browser limits what a page may send to another origin, but it does not
stop everything:

- A page may send a `GET` or a `POST` request to any address without asking
  the server first, as long as the body is declared as `text/plain` or as
  one of the two form types. The page cannot read the answer, but the
  request arrives and is carried out. The agent read a start request as
  JSON whatever its `Content-Type` was, so such a request started a process
  (defect F12 of the review after M3).
- For any other method or content type the browser first sends an `OPTIONS`
  request. The agent gives no permission in its answer, and the browser
  does not send the real request.
- A page can point its own host name at the loopback address after the
  browser has loaded the page (DNS rebinding). The browser then treats the
  agent as the page's own site: the limits above do not apply, and the page
  reads the answers.

What a browser adds to a request and a page cannot change:

- An `Origin` header on every request with a method other than `GET` and
  `HEAD`, and on every request that a script sends to another origin in
  order to read the answer.
- A `Host` header with the host name the page used. After a rebinding this
  is the page's host name, not an address of the agent.

The agent serves no page of its own, so no client of the API runs in a page.
A browser does not hold a client certificate unless someone installs one,
so mutual TLS ([ADR 0008](0008-mutual-tls.md)) keeps pages out by itself.

## Decision
The agent applies three checks.

1. **A request with an `Origin` header is refused**, with status 403 and the
   code `origin_not_allowed`. This holds in every mode, for every method and
   path, and for every value, the agent's own address included. The agent
   sends no header that would let a page read an answer.
2. **A JSON request body must be sent as `application/json`**, in every mode.
   Anything else is refused with status 415 and the code
   `unsupported_media_type`. A request without a body needs no
   `Content-Type`. The content of an uploaded file is not JSON and is not
   checked.
3. **An agent in developer mode that listens on a loopback address answers
   only when the `Host` header names a loopback address or `localhost`.**
   Anything else is refused with status 403 and the code `host_not_allowed`.
   The port is not compared, so a forwarded port works. Whether the check
   applies is decided by the address that was bound, not by the setting.

A refusal for the first or third reason is written to the agent's log as a
warning, with the origin or host, the method and the path.

The first check is the one that closes the defect. The second is not needed
while the first holds; it is kept because it costs a client nothing and
does not rest on the browser sending `Origin`. The third is the only one
that sees a rebinding.

The third check does not apply:

- **with mutual TLS.** The agent does not know the names it is reached by,
  and clients check the certificate chain, not the name (ADR 0008).
- **in developer mode with `developer.allow_non_loopback`.** Other machines
  address the agent by names it does not know. That setting already states
  that anyone who can reach the port can use the agent.

## Alternatives considered
- **Compare `Origin` with `Host` and accept a match.** This is the usual
  rule for a server that has pages of its own. The agent has none, so a
  match never means a client of the API. It would also accept a page served
  from the agent's address by another program.
- **Require `application/json` and nothing else.** Stop requests and
  directory creation take no body, so they have no `Content-Type` to check.
  A page could still send them.
- **Check `Host` in every mode.** It would need a setting that lists the
  agent's names, on machines whose names are assigned by the network, to
  defend a mode that a page cannot enter without a client certificate.
- **Also refuse a request that a browser marks with `Sec-Fetch-Site` as
  coming from a page.** This would close the gap named below. It was left
  out because the header is recent, is sent only to addresses the browser
  treats as trustworthy, and a rule that reads it has to keep the case of a
  person who types the agent's address into a browser. It can be added
  without changing the checks above.
- **A token that developer mode prints at start and every request must
  carry.** It keeps out every local program that was not given the token,
  not only browsers. It also ends "runs with no setup", which is what
  developer mode is for (SEC-2).
- **Answer `OPTIONS` requests with permissions for chosen origins.** No
  client needs it.

## Consequences
- A page on another origin cannot start or stop a process, write or remove
  a file, or create a directory through the browser.
- A page that rebinds its name cannot reach an agent on a loopback address.
  It can reach a developer mode agent that listens on other addresses, from
  a browser on a machine that can reach it. The `Origin` check still
  refuses its requests that change something; its `GET` requests are
  answered and it can read them. This is within what
  `developer.allow_non_loopback` already gives up.
- A page can still make a loopback agent carry out a `GET` request, sent
  the way an image is loaded, which has no `Origin` header. The page cannot
  read the answer. It can make the agent do the work of a read, and it may
  learn from timing whether a path exists.
- A client must send `Content-Type: application/json` with a JSON body.
  Tools that send a form type by default, such as `curl -d`, need the
  header named.
- A developer who reaches a loopback agent through a host name of their own
  is refused with `host_not_allowed`. The loopback address and `localhost`
  work, also through a forwarded port.
- A client that runs in a web page is not possible without a new decision.
