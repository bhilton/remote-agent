// Package acceptance is the acceptance suite of remote-agent (ADR 0015,
// ADR 0022).
//
// The suite is black-box. It builds the agent once or uses the prebuilt bundle,
// starts its own
// agents and looks at them only through the public contract: the command
// line, the API by way of the client package, and the documented files in
// the state location. It never imports a package under internal/, and a test
// in the suite enforces that.
//
// Run it with:
//
//	go test ./acceptance/...
//
// Use bothModes for a distinct exchange that depends on the transport
// (ADR 0022). To run just the TLS subtest of a resumed download, use
//
//	go test ./acceptance -run '^TestDownloadIsResumed$/^tls$'
//
// Every response an agent sends to the suite is checked against
// api/openapi.yaml, which is the reference that is independent of both the
// agent and the client. The check is stricter than the document: a field
// the document does not list fails the case.
//
// Each case starts with a call to covers that names the requirement IDs from
// docs/design.md, or the decision records, that the case checks.
package acceptance
