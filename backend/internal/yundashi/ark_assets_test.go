package yundashi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestArkAccessKeyAndProxyAction(t *testing.T) {
	bUnauth := newTestBridge(t, "http://127.0.0.1:1", nil)
	if _, err := bUnauth.GetArkAccessKey(context.Background(), 1); err == nil {
		t.Fatal("expected unauthenticated error")
	}

	var keyCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/desktop-auth/session":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "fresh", Path: "/"})
			w.WriteHeader(http.StatusOK)
		case "/api/token/42/access-key":
			if keyCalls.Add(1) == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"access_key": "ak-test", "secret_key": "sk-test"},
			})
		case "/api/desktop-auth/ark/action":
			if r.URL.Query().Get("Action") != "CreateAsset" || r.URL.Query().Get("Version") != "2024-01-01" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if got := r.Header.Get("Authorization"); len(got) <= 7 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Result":{"Id":"asset-123"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{DesktopToken: "dt-1", UserID: 7})
	ak, err := b.GetArkAccessKey(context.Background(), 42)
	if err != nil || ak.AccessKey != "ak-test" || ak.SecretKey != "sk-test" {
		t.Fatalf("GetArkAccessKey = (%+v, %v)", ak, err)
	}
	status, _, raw, err := b.ProxyArkAction(context.Background(), "CreateAsset", []byte(`{"Name":"test"}`))
	if err != nil || status != http.StatusOK || string(raw) != `{"Result":{"Id":"asset-123"}}` {
		t.Fatalf("ProxyArkAction = (%d, %q, %v)", status, string(raw), err)
	}
}
