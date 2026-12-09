package server

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/store"
)

func TestHandlerPanicAnswersInternalError(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var logs bytes.Buffer
	s, err := New(Config{DataDir: dir, Logger: slog.New(slog.NewTextHandler(&logs, nil))}, st)
	if err != nil {
		t.Fatal(err)
	}
	s.mux.HandleFunc("GET /tests/panic", func(http.ResponseWriter, *http.Request) { panic("handler bug") })

	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tests/panic", nil))
	var body J
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusInternalServerError || body["Error"] != "Internal error" {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(logs.String(), "handler bug") || !strings.Contains(logs.String(), "recover_test.go") {
		t.Fatalf("the panic and its stack were not logged: %s", logs.String())
	}

	// http.ErrAbortHandler still aborts the request as net/http intends.
	s.mux.HandleFunc("GET /tests/abort", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	defer func() {
		if p := recover(); p != http.ErrAbortHandler { //nolint:errorlint // comparing a panic value
			t.Fatalf("recovered %v, want http.ErrAbortHandler", p)
		}
	}()
	s.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/tests/abort", nil))
	t.Fatal("ErrAbortHandler was swallowed")
}
