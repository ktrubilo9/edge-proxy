package handler

import (
	"net/http"
	"testing"
)

func TestClientErrorStatusFollowsTheFirstProblem(t *testing.T) {
	msg := "invalid proxy port: 0\nduplicate backend id: b"
	if got := clientErrorStatus(msg); got != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d for %q", got, http.StatusBadRequest, msg)
	}
	if got := clientErrorStatus("duplicate backend id: b"); got != http.StatusConflict {
		t.Fatalf("status = %d, want conflict", got)
	}
	if got := clientErrorStatus("backend does not exist in config: b"); got != http.StatusNotFound {
		t.Fatalf("status = %d, want not found", got)
	}
}
