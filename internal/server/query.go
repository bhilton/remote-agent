package server

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"
)

// queryOf returns the query parameters of a request after checking that the
// endpoint knows each of them.
//
// A parameter the endpoint does not know is refused instead of ignored. A
// mistyped "timeuot" would otherwise silently wait for the default time, and
// a parameter from a newer version of the API would silently do nothing.
func queryOf(r *http.Request, known ...string) (url.Values, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, invalidRequest("the query string is not valid: %v", err)
	}
	for name := range query {
		if !slices.Contains(known, name) {
			return nil, invalidRequest("the query parameter %q is not known here", name)
		}
	}
	return query, nil
}

// single returns the value of a parameter that may be given once, and
// whether it was given.
func single(query url.Values, name string) (value string, given bool, err error) {
	values := query[name]
	switch len(values) {
	case 0:
		return "", false, nil
	case 1:
		return values[0], true, nil
	}
	return "", false, invalidRequest("the query parameter %q is given more than once", name)
}

// integerParameter returns a whole number between min and max, or fallback
// when the parameter is not given. A value that is given and is not such a
// number, the empty one included, is refused: it never falls back.
func integerParameter(query url.Values, name string, fallback, min, max int64) (int64, error) {
	text, given, err := single(query, name)
	if err != nil || !given {
		return fallback, err
	}
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil || value < min || value > max {
		return 0, invalidRequest("%s: %q must be a whole number from %d to %d", name, text, min, max)
	}
	return value, nil
}

// booleanParameter returns true or false, or false when the parameter is not
// given.
func booleanParameter(query url.Values, name string) (bool, error) {
	text, _, err := single(query, name)
	if err != nil {
		return false, err
	}
	switch text {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	}
	return false, invalidRequest("%s: %q must be \"true\" or \"false\"", name, text)
}

// heartbeatInterval returns zero for raw process output. File following
// always repeats the cursor, even without an explicit interval.
func heartbeatInterval(query url.Values, continuous bool, fallback int64) (time.Duration, error) {
	if !continuous && query.Has("heartbeat_seconds") {
		return 0, invalidRequest("heartbeat_seconds requires continuous following")
	}
	seconds, err := integerParameter(query, "heartbeat_seconds", fallback, 1, 300)
	return time.Duration(seconds) * time.Second, err
}
