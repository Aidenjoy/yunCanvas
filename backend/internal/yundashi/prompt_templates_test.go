package yundashi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestListPromptTemplatesUnauthenticatedAndRetry(t *testing.T) {
	bUnauth := newTestBridge(t, "http://127.0.0.1:1", nil)
	res, err := bUnauth.ListPromptTemplates(context.Background(), 1, 20, "", "", "")
	if err != nil || res.Authenticated || res.Reason != "unauthenticated" {
		t.Fatalf("unexpected unauth result: %+v err=%v", res, err)
	}

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/desktop-auth/session":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "fresh", Path: "/"})
			w.WriteHeader(http.StatusOK)
		case "/api/prompt/":
			if calls.Add(1) == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.URL.Query().Get("visibility") != "public" || r.URL.Query().Get("tag") != "cyber" {
				t.Fatalf("unexpected query: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"total": 1,
					"items": []map[string]any{
						{"id": 5, "title": "赛博夜景", "content": "neon rain", "tags": "cyber,night", "visibility": "public", "useCount": 12},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{DesktopToken: "dt-1", UserID: 7})
	out, err := b.ListPromptTemplates(context.Background(), 1, 20, "public", "cyber", "")
	if err != nil || !out.Authenticated || len(out.Items) != 1 || len(out.Items[0].Tags) != 2 {
		t.Fatalf("ListPromptTemplates = (%+v, %v)", out, err)
	}
}
