package server

import (
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// This file holds the checks that keep a web page from using the agent
// through a browser on a machine that can reach it (ADR 0034). A browser
// lets a page send some requests to any address without asking the server
// first, and the page needs no credentials where the agent asks for none.

// refuseOrigin refuses every request that has an Origin header.
//
// A browser adds the header to each request of a page that goes to another
// origin or that can change something, and a page cannot remove it. The
// agent serves no page, so there is no origin whose requests it expects,
// its own address included: a request with the header is never from a
// client of the API. Comparing the header with the Host header instead
// would let a page through that was served from the agent's own address by
// something else.
//
// The check applies to every method. A request without a body, such as a
// stop request, has nothing else that tells it from a client's.
func refuseOrigin(next http.Handler, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origins := r.Header.Values("Origin"); len(origins) > 0 {
			log.Warn("refused a request from a web page",
				"origin", strings.Join(origins, ", "), "method", r.Method, "path", r.URL.Path)
			writeError(w, http.StatusForbidden, codeOriginNotAllowed,
				"the request has an Origin header, so it comes from a web page; the agent answers no web page")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// LoopbackHostOnly returns a handler that passes a request on to next only
// when its Host header names a loopback address or "localhost". The port is
// not looked at, so a forwarded port works. Refusals are written to log.
//
// It is for an agent that serves without authentication on a loopback
// address. A page can point its own host name at the loopback address
// after the browser has loaded it. The browser then takes the agent for
// the page's own site: it sends no Origin header and lets the page read the
// answers. The Host header still carries the page's host name, and that is
// the only sign.
//
// An agent that other machines reach cannot use it: they address the agent
// by names the agent does not know.
func LoopbackHostOnly(next http.Handler, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHost(r.Host) {
			log.Warn("refused a request addressed to another host",
				"host", r.Host, "method", r.Method, "path", r.URL.Path)
			writeError(w, http.StatusForbidden, codeHostNotAllowed,
				"the Host header must name a loopback address or localhost: "+
					"this agent serves without authentication, for the machine it runs on only")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isLoopbackHost reports whether the value of a Host header, with or
// without a port, is a loopback IP address or the name "localhost".
//
// No other name is accepted, although some resolve to the loopback address
// by convention. What a name resolves to is the resolver's decision, and
// the resolver is what the check must not depend on.
func isLoopbackHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		// No port. An IPv6 address still has its brackets.
		host = strings.TrimSuffix(strings.TrimPrefix(hostport, "["), "]")
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	// Unmap so that the IPv4 loopback written as an IPv6 address
	// (::ffff:127.0.0.1) is recognised too.
	return err == nil && addr.Unmap().IsLoopback()
}

// requireJSON refuses a request whose body is not declared as JSON.
//
// The agent would read the body as JSON whatever the header says. The
// header is checked because of what a browser does with it: a page may
// send text/plain and the two form types to another origin without asking
// the server first, and for application/json it must ask, which the agent
// answers with a refusal. A request that passes this check therefore did
// not come from a page on another origin, also in a browser that sends no
// Origin header.
func requireJSON(r *http.Request) error {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return &apiError{
			status:  http.StatusUnsupportedMediaType,
			code:    codeUnsupportedMediaType,
			message: "the body must be sent with the header Content-Type: application/json",
		}
	}
	return nil
}
