package server

import (
	"net/http"
	"testing"
)

func TestFollowEndRefusesContinuousRequest(t *testing.T) {
	api := newTestAPI(t)
	path := target("/v1/follow", t.TempDir(), "start", "end", "once", "false")
	requireError(t, "continuous checkpoint", api.do(http.MethodGet, path, ""), http.StatusBadRequest, codeInvalidRequest)
}
