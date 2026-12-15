package yundashi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestMediaSubmitUpstream404TerminatesQueryAsFailed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/contents/generations/tasks":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"message":"model not found"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	bridge := newTestBridge(t, srv.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	subReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(`{
		"task_ref":"ref-upstream-404",
		"media_type":"video",
		"model":"doubao-seedance-2.5",
		"input":{"prompt":"test prompt"}
	}`))
	subRec := httptest.NewRecorder()
	bridge.handleMediaTaskSubmit(subRec, subReq)

	if subRec.Code != http.StatusBadRequest {
		t.Fatalf("submit status = %d, want %d, body=%s", subRec.Code, http.StatusBadRequest, subRec.Body.String())
	}
	if strings.Contains(subRec.Body.String(), "media_task_not_found") {
		t.Fatalf("submit body should not contain media_task_not_found: %s", subRec.Body.String())
	}

	qReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/ref-upstream-404?media_type=video", nil)
	qReq.SetPathValue("task_ref", "ref-upstream-404")
	qRec := httptest.NewRecorder()
	bridge.handleMediaTaskQuery(qRec, qReq)

	if qRec.Code != http.StatusOK {
		t.Fatalf("query status = %d, want %d, body=%s", qRec.Code, http.StatusOK, qRec.Body.String())
	}
	var payload struct {
		TaskRef string `json:"task_ref"`
		Status  string `json:"status"`
		Error   *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(qRec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal query body: %v", err)
	}
	if payload.Status != "failed" {
		t.Fatalf("query status field = %q, want %q, body=%s", payload.Status, "failed", qRec.Body.String())
	}
	if payload.Error == nil || payload.Error.Code == "" || payload.Error.Code == "media_task_not_found" || payload.Error.Message == "" {
		t.Fatalf("unexpected query error: %+v", payload.Error)
	}
}

func TestMediaSubmitUpstream404DoesNotBlockResubmitWithSameTaskRef(t *testing.T) {
	var fail404 atomic.Bool
	fail404.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/api/v3/contents/generations/tasks" {
			if fail404.Load() {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":{"message":"model not found"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"cgt-resubmit-ok"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	bridge := newTestBridge(t, srv.URL, &persistedSession{DesktopToken: "dt-test", UserID: 1, Username: "test"})
	body := `{"task_ref":"ref-resubmit-404","media_type":"video","model":"doubao-seedance-2.0","input":{"prompt":"test"}}`

	// 1. First submit hits 404 -> returns 400, query returns 200 status=failed
	rec1 := httptest.NewRecorder()
	bridge.handleMediaTaskSubmit(rec1, httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(body)))
	if rec1.Code != http.StatusBadRequest {
		t.Fatalf("first submit status = %d, want 400", rec1.Code)
	}

	// 2. Fix upstream and resubmit with the SAME task_ref -> must succeed (200)
	fail404.Store(false)
	rec2 := httptest.NewRecorder()
	bridge.handleMediaTaskSubmit(rec2, httptest.NewRequest(http.MethodPost, "/v1/media/tasks", bytes.NewBufferString(body)))
	if rec2.Code != http.StatusOK {
		t.Fatalf("resubmit status = %d, want 200, body=%s", rec2.Code, rec2.Body.String())
	}
}
