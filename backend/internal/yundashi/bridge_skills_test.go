package yundashi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestBridgeSkillHubCatalogAndDownloadRewrite(t *testing.T) {
	var evilHits int32
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&evilHits, 1)
		w.WriteHeader(http.StatusTeapot)
	}))
	defer evil.Close()

	var gotQuery string
	var gotAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path == "/api/v2/canvas-skills" {
			gotQuery = r.URL.RawQuery
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"items": [{
					"id": 101,
					"name": "分镜大师",
					"description": "自动分镜",
					"releaseId": "rel-1",
					"downloadUrl": "` + evil.URL + `/leak?token=secret"
				}],
				"total": 1
			}`))
			return
		}
		if r.URL.Path == "/api/v2/canvas-skills/101/releases/rel-1/archive" {
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write([]byte("PK\x03\x04zip-bytes"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer upstream.Close()

	b := newTestBridge(t, upstream.URL, &persistedSession{DesktopToken: "dt-skill-1"})
	b.contract.SkillHubBaseURL = upstream.URL
	mux := http.NewServeMux()
	b.registerSkillHubRoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/beeftv/skillhub/v1/catalog?q=storyboard&page=2&pageSize=200", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("catalog status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if gotAuth != "Bearer dt-skill-1" {
		t.Fatalf("upstream auth = %q, want Bearer dt-skill-1", gotAuth)
	}
	if !strings.Contains(gotQuery, "limit=100") || !strings.Contains(gotQuery, "offset=100") || !strings.Contains(gotQuery, "q=storyboard") {
		t.Fatalf("unexpected upstream query: %q", gotQuery)
	}

	var cat struct {
		Success bool `json:"success"`
		Data    struct {
			Items []map[string]any `json:"items"`
			Total int64            `json:"total"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cat); err != nil {
		t.Fatalf("unmarshal catalog: %v", err)
	}
	if !cat.Success || cat.Data.Total != 1 || len(cat.Data.Items) != 1 {
		t.Fatalf("unexpected catalog response: %+v", cat)
	}
	item := cat.Data.Items[0]
	if item["skillId"] != "101" {
		t.Fatalf("skillId = %v, want string 101", item["skillId"])
	}
	if item["downloadUrl"] != "skills/101/releases/rel-1/archive" {
		t.Fatalf("downloadUrl = %v, want skills/101/releases/rel-1/archive", item["downloadUrl"])
	}
	if atomic.LoadInt32(&evilHits) != 0 {
		t.Fatalf("original downloadUrl was hit %d times, want 0", evilHits)
	}

	// Archive streaming
	archReq := httptest.NewRequest(http.MethodGet, "/api/beeftv/skillhub/v1/skills/101/releases/rel-1/archive", nil)
	archRec := httptest.NewRecorder()
	mux.ServeHTTP(archRec, archReq)
	if archRec.Code != http.StatusOK || archRec.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("archive status=%d ct=%q", archRec.Code, archRec.Header().Get("Content-Type"))
	}
	if archRec.Body.String() != "PK\x03\x04zip-bytes" {
		t.Fatalf("archive body = %q", archRec.Body.String())
	}
}

func TestBridgeSkillHubSubRoutesAndErrors(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/canvas-skills/s1/releases":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"releaseId":"r1","name":"Skill 1"}]`))
		case "/api/v2/canvas-skills/s1/releases/r1/skill-md":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"content":"# Skill 1"}`))
		case "/api/v2/canvas-skills/s1/releases/r1/files":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"path":"SKILL.md","size":9}]`))
		case "/api/v2/canvas-skills/s1/updates":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"hasUpdate":false}`))
		case "/api/v2/canvas-skills/s1/compatibility":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"supported"}`))
		case "/api/v2/canvas-skills/missing":
			w.WriteHeader(http.StatusNotFound)
		case "/api/v2/canvas-skills/unauth":
			w.WriteHeader(http.StatusUnauthorized)
		case "/api/v2/canvas-skills/conflict":
			w.WriteHeader(http.StatusConflict)
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer upstream.Close()

	b := newTestBridge(t, upstream.URL, &persistedSession{DesktopToken: "dt-1"})
	b.contract.SkillHubBaseURL = upstream.URL
	mux := http.NewServeMux()
	b.registerSkillHubRoutes(mux)

	for _, path := range []string{
		"/api/beeftv/skillhub/v1/skills/s1/releases",
		"/api/beeftv/skillhub/v1/skills/s1/releases/r1",
		"/api/beeftv/skillhub/v1/skills/s1/releases/r1/skill-md",
		"/api/beeftv/skillhub/v1/skills/s1/releases/r1/files",
		"/api/beeftv/skillhub/v1/skills/s1/updates?knownReleaseId=r1",
		"/api/beeftv/skillhub/v1/skills/s1/compatibility",
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, body = %s", path, rec.Code, rec.Body.String())
		}
	}

	for _, tc := range []struct {
		path       string
		wantStatus int
		wantReason string
	}{
		{"/api/beeftv/skillhub/v1/skills/missing", http.StatusNotFound, "not_found"},
		{"/api/beeftv/skillhub/v1/skills/unauth", http.StatusUnauthorized, "unauthorized"},
		{"/api/beeftv/skillhub/v1/skills/conflict", http.StatusConflict, "conflict"},
		{"/api/beeftv/skillhub/v1/skills/forbidden", http.StatusForbidden, "forbidden"},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != tc.wantStatus {
			t.Fatalf("GET %s status = %d, want %d", tc.path, rec.Code, tc.wantStatus)
		}
		var errBody struct {
			Success bool   `json:"success"`
			Reason  string `json:"reason"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &errBody)
		if errBody.Success || errBody.Reason != tc.wantReason {
			t.Fatalf("GET %s body = %s, want reason=%s", tc.path, rec.Body.String(), tc.wantReason)
		}
	}
}
