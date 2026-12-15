package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"path/filepath"
	"sync"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"
)

// apiDocument is api/openapi.yaml, loaded for checking responses against it
// (ADR 0022). The document is the reference that is independent of both the
// agent and the client: a field misspelled the same way in both would pass
// every other check of the suite (ADR 0021).
//
// The library's defaults let several violations pass. This type closes them:
// it requires every status to be documented, refuses properties the document
// does not list, and reports what the library never checks instead of
// passing it. openapi_check_test.go holds one wrong response for each rule,
// so that a library upgrade that reopens a gap fails the suite.
type apiDocument struct {
	router       routers.Router
	errorSchema  *openapi3.Schema
	frameSchema  *openapi3.Schema
	outputSchema *openapi3.Schema
}

// loadAPIDocument loads the document once for the whole run.
var loadAPIDocument = sync.OnceValues(func() (*apiDocument, error) {
	path := filepath.Join(contractRoot, "api", "openapi.yaml")
	doc, err := openapi3.NewLoader().LoadFromFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := doc.Validate(context.Background()); err != nil {
		return nil, fmt.Errorf("%s is not a valid OpenAPI document: %w", path, err)
	}
	// With servers listed, the router matches only requests to those hosts.
	// The suite's agents are on a loopback address and a port of their own.
	doc.Servers = nil
	closeObjectSchemas(doc)
	router, err := gorillamux.NewRouter(doc)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	errorSchema := doc.Components.Schemas["Error"]
	if errorSchema == nil || errorSchema.Value == nil {
		return nil, fmt.Errorf("%s defines no Error schema", path)
	}
	frameSchema := doc.Components.Schemas["FollowEvent"]
	if frameSchema == nil || frameSchema.Value == nil {
		return nil, fmt.Errorf("%s defines no FollowEvent schema", path)
	}
	outputSchema := doc.Components.Schemas["OutputEvent"]
	if outputSchema == nil || outputSchema.Value == nil {
		return nil, fmt.Errorf("%s defines no OutputEvent schema", path)
	}
	return &apiDocument{outputSchema: outputSchema.Value, router: router, errorSchema: errorSchema.Value, frameSchema: frameSchema.Value}, nil
})

// check reports how a response differs from the document, or nil.
func (d *apiDocument) check(request *http.Request, status int, header http.Header, body []byte) error {
	// The library accepts these without looking at them. No endpoint uses
	// them yet; when one does, it needs a check of its own here.
	if request.Method == http.MethodHead {
		return errors.New("responses to HEAD requests cannot be checked against the document")
	}
	switch status {
	case http.StatusMovedPermanently, http.StatusNotModified, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return fmt.Errorf("responses with status %d cannot be checked against the document", status)
	}

	route, pathParams, err := d.router.FindRoute(request)
	switch {
	case errors.Is(err, routers.ErrPathNotFound):
		return d.checkGeneralError(http.StatusNotFound, "not_found", status, header, body)
	case errors.Is(err, routers.ErrMethodNotAllowed):
		if header.Get("Allow") == "" {
			return errors.New("the method is not documented for this path, and the response has no Allow header")
		}
		return d.checkGeneralError(http.StatusMethodNotAllowed, "method_not_allowed", status, header, body)
	case err != nil:
		return err
	}
	if err := checkNoUndocumentedBody(route, status, body); err != nil {
		return err
	}
	input := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{
			Request:    request,
			PathParams: pathParams,
			Route:      route,
		},
		Status: status,
		Header: header,
		// Without IncludeResponseStatus a status that the document does
		// not list would pass.
		Options: &openapi3filter.Options{IncludeResponseStatus: true, MultiError: true},
	}
	input.SetBodyBytes(body)
	return openapi3filter.ValidateResponse(request.Context(), input)
}

// Content types of responses that carry bytes and no JSON document. Such a
// response can stay open for a long time, or be larger than memory.
const (
	// byteStream is the content of a file or of captured output.
	byteStream = "application/octet-stream"
	// tarStream is a directory as one archive.
	tarStream = "application/x-tar"
	// followStream is the frames of a follow response. Its lines have a
	// schema, which frameChecker applies.
	followStream = "application/vnd.remote-agent.follow"
	outputStream = "application/vnd.remote-agent.output"
)

// isStream reports whether a response with this content type is handed on
// unread.
func isStream(contentType string) bool {
	return contentType == byteStream || contentType == tarStream || contentType == followStream || contentType == outputStream
}

// checkStream reports how a response that carries a stream of the content
// type differs from the document, or nil. The document must describe that
// content type for this operation and status.
func (d *apiDocument) checkStream(request *http.Request, status int, contentType string) error {
	route, _, err := d.router.FindRoute(request)
	if err != nil {
		return fmt.Errorf("a stream was sent for a request that matches no documented operation: %w", err)
	}
	response := route.Operation.Responses.Status(status)
	if response == nil || response.Value == nil {
		return errors.New("status is not supported")
	}
	if response.Value.Content.Get(contentType) == nil {
		return fmt.Errorf("the document describes no %s for status %d", contentType, status)
	}
	if response.Value.Content.Get(outputStream) != nil {
		q := request.URL.Query()
		if (contentType == outputStream) != q.Has("heartbeat_seconds") || (contentType == outputStream && q.Get("follow") != "true") {
			return fmt.Errorf("%s does not match the requested output mode", contentType)
		}
	}
	return nil
}

// checkFrame checks each line against the schema for its media type.
// It returns the number of raw bytes that the line announces after itself.
func (d *apiDocument) checkFrame(contentType string, line []byte, offset int64) (following int, err error) {
	var value any
	if err := json.Unmarshal(line, &value); err != nil {
		return 0, fmt.Errorf("the line is not JSON: %w", err)
	}
	schema := d.frameSchema
	if contentType == outputStream {
		schema = d.outputSchema
	}
	if err := schema.VisitJSON(value, openapi3.MultiErrors(), openapi3.VisitAsResponse()); err != nil {
		return 0, err
	}
	// The schema passed, so the value is an object and len, if present, a
	// number that is not negative.
	frame := value.(map[string]any)
	length, _ := frame["len"].(float64)
	if (frame["event"] == "data") != (length > 0) {
		return 0, fmt.Errorf("event %q with len %v: only a data frame carries bytes, and it always does", frame["event"], length)
	}
	if contentType == outputStream {
		switch frame["event"] {
		case "heartbeat":
			if len(frame) != 1 {
				return 0, errors.New("a heartbeat carries only event")
			}
		case "data":
			var header struct {
				Offset *int64 `json:"offset"`
			}
			if json.Unmarshal(line, &header) != nil || header.Offset == nil || *header.Offset != offset || offset > math.MaxInt64-int64(length) {
				return 0, fmt.Errorf("expected data at offset %d", offset)
			}
		default:
			return 0, fmt.Errorf("undocumented output event %q", frame["event"])
		}
	}
	return int(length), nil
}

// checkGeneralError checks the response to a request that matches no
// operation in the document. The document describes these in words: an
// unknown path is answered with 404 and a wrong method with 405, both with
// the Error schema.
func (d *apiDocument) checkGeneralError(wantStatus int, wantCode string, status int, header http.Header, body []byte) error {
	if status != wantStatus {
		return fmt.Errorf("the request matches no documented operation, so the status must be %d; it is %d", wantStatus, status)
	}
	if contentType := header.Get("Content-Type"); contentType != "application/json" {
		return fmt.Errorf("the Content-Type of an error is %q, want application/json", contentType)
	}
	var value any
	if err := json.Unmarshal(body, &value); err != nil {
		return fmt.Errorf("the error body is not JSON: %w", err)
	}
	if err := d.errorSchema.VisitJSON(value, openapi3.MultiErrors(), openapi3.VisitAsResponse()); err != nil {
		return fmt.Errorf("the error body does not match the Error schema: %w", err)
	}
	// The schema passed, so the path to the code exists.
	if code := value.(map[string]any)["error"].(map[string]any)["code"]; code != wantCode {
		return fmt.Errorf("error.code is %q, want %q", code, wantCode)
	}
	return nil
}

// checkNoUndocumentedBody refuses a body on a response that the document
// describes without content. The library does not look at such a body.
func checkNoUndocumentedBody(route *routers.Route, status int, body []byte) error {
	response := route.Operation.Responses.Status(status)
	if response == nil || response.Value == nil || len(response.Value.Content) > 0 || len(body) == 0 {
		return nil
	}
	return fmt.Errorf("the document describes status %d without a body, but the response has one", status)
}

// closeObjectSchemas makes every object schema of the document refuse
// properties it does not list.
//
// The document itself leaves objects open, because fields are only ever
// added within /v1 and a client must ignore the ones it does not know. The
// suite runs against the agent built from the same commit as the document,
// where an unlisted field is a field someone forgot to document.
func closeObjectSchemas(doc *openapi3.T) {
	seen := map[*openapi3.Schema]bool{}
	for _, schema := range doc.Components.Schemas {
		closeSchema(schema, seen)
	}
	for _, response := range doc.Components.Responses {
		closeResponse(response, seen)
	}
	for _, item := range doc.Paths.Map() {
		for _, operation := range item.Operations() {
			for _, response := range operation.Responses.Map() {
				closeResponse(response, seen)
			}
		}
	}
}

func closeResponse(response *openapi3.ResponseRef, seen map[*openapi3.Schema]bool) {
	if response == nil || response.Value == nil {
		return
	}
	for _, mediaType := range response.Value.Content {
		closeSchema(mediaType.Schema, seen)
	}
}

// closeSchema closes one schema and the schemas inside it. Schemas combined
// with allOf are not supported: closing each part would make it refuse the
// properties of the others. The document has none.
func closeSchema(ref *openapi3.SchemaRef, seen map[*openapi3.Schema]bool) {
	if ref == nil || ref.Value == nil || seen[ref.Value] {
		return
	}
	schema := ref.Value
	seen[schema] = true
	if len(schema.Properties) > 0 && schema.AdditionalProperties.Has == nil && schema.AdditionalProperties.Schema == nil {
		closed := false
		schema.AdditionalProperties.Has = &closed
	}
	for _, property := range schema.Properties {
		closeSchema(property, seen)
	}
	closeSchema(schema.Items, seen)
	closeSchema(schema.AdditionalProperties.Schema, seen)
}
