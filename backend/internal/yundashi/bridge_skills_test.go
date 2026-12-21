package yundashi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestBridgeSkillHubCatalogSearchAndDownloadRewrite(t *testing.T) {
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
					"description": "由 BeefTV 提供的自动分镜",
					"author": "BeefTV 官方",
					"sourceUrl": "https://beeftv.cn/skills/101",
					"version": "1.2.3",
					"releaseId": "rel-1",
					"fileManifest": [{"path": "SKILL.md", "size": 12}],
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
	b.contract.ProductName = "云大师画布"
	b.contract.SkillHubBaseURL = upstream.URL
	mux := http.NewServeMux()
	b.registerSkillHubRoutes(mux)

	for _, endpoint := range []string{
		"/api/beeftv/skillhub/v1/catalog?q=storyboard&page=2&pageSize=200",
		"/api/beeftv/skillhub/v1/search?q=storyboard&page=2&pageSize=200",
	} {
		req := httptest.NewRequest(http.MethodGet, endpoint, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, body = %s", endpoint, rec.Code, rec.Body.String())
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
			t.Fatalf("unmarshal %s: %v", endpoint, err)
		}
		if !cat.Success || cat.Data.Total != 1 || len(cat.Data.Items) != 1 {
			t.Fatalf("unexpected %s response: %+v", endpoint, cat)
		}
		item := cat.Data.Items[0]
		if item["skillId"] != "101" {
			t.Fatalf("skillId = %v, want string 101", item["skillId"])
		}
		if item["versionLabel"] != "1.2.3" {
			t.Fatalf("versionLabel = %v, want 1.2.3", item["versionLabel"])
		}
		if _, ok := item["files"].([]any); !ok {
			t.Fatalf("files missing from mapped release: %+v", item)
		}
		if item["author"] != "云大师画布官方" {
			t.Fatalf("author not sanitized: %v", item["author"])
		}
		if strings.Contains(item["description"].(string), "BeefTV") {
			t.Fatalf("description not sanitized: %v", item["description"])
		}
		if strings.Contains(item["sourceUrl"].(string), "beeftv.cn") {
			t.Fatalf("sourceUrl not sanitized: %v", item["sourceUrl"])
		}
		if item["downloadUrl"] != "skills/101/releases/rel-1/archive" {
			t.Fatalf("downloadUrl = %v, want skills/101/releases/rel-1/archive", item["downloadUrl"])
		}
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

func TestBridgeSkillHubReleasesItemsEnvelopeFileAndErrors(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/canvas-skills/s1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"s1","name":"Skill 1","author":"BeefTV 官方","description":"BeefTV 说明"}`))
		case "/api/v2/canvas-skills/s1/releases":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"releaseId":"r1","version":"2.0.0","fileManifest":[{"path":"SKILL.md","size":9}],"downloadUrl":"https://evil.invalid/raw"}],"total":1}`))
		case "/api/v2/canvas-skills/s1/releases/r1/skill-md":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"content":"# Skill 1 by BeefTV"}`))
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
	b.contract.ProductName = "云大师画布"
	b.contract.SkillHubBaseURL = upstream.URL
	mux := http.NewServeMux()
	b.registerSkillHubRoutes(mux)

	// /releases wraps {items, total} and rewrites downloadUrl
	relRec := httptest.NewRecorder()
	mux.ServeHTTP(relRec, httptest.NewRequest(http.MethodGet, "/api/beeftv/skillhub/v1/skills/s1/releases", nil))
	if relRec.Code != http.StatusOK {
		t.Fatalf("GET /releases status=%d body=%s", relRec.Code, relRec.Body.String())
	}
	var relList struct {
		Success bool `json:"success"`
		Data    struct {
			Items []map[string]any `json:"items"`
			Total int64            `json:"total"`
		} `json:"data"`
	}
	_ = json.Unmarshal(relRec.Body.Bytes(), &relList)
	if !relList.Success || relList.Data.Total != 1 || len(relList.Data.Items) != 1 {
		t.Fatalf("unexpected /releases: %+v", relList)
	}
	if relList.Data.Items[0]["downloadUrl"] != "skills/s1/releases/r1/archive" {
		t.Fatalf("downloadUrl not rewritten: %v", relList.Data.Items[0]["downloadUrl"])
	}

	// /releases/r1 merges skill detail metadata & maps version/fileManifest
	detRec := httptest.NewRecorder()
	mux.ServeHTTP(detRec, httptest.NewRequest(http.MethodGet, "/api/beeftv/skillhub/v1/skills/s1/releases/r1", nil))
	if detRec.Code != http.StatusOK {
		t.Fatalf("GET /releases/r1 status=%d body=%s", detRec.Code, detRec.Body.String())
	}
	var det struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(detRec.Body.Bytes(), &det)
	if det.Data["versionLabel"] != "2.0.0" || det.Data["name"] != "Skill 1" || det.Data["author"] != "云大师画布官方" {
		t.Fatalf("unexpected release detail: %+v", det.Data)
	}

	// /file?path=SKILL.md returns FileChunk with sanitized content
	fileRec := httptest.NewRecorder()
	mux.ServeHTTP(fileRec, httptest.NewRequest(http.MethodGet, "/api/beeftv/skillhub/v1/skills/s1/releases/r1/file?path=SKILL.md", nil))
	if fileRec.Code != http.StatusOK {
		t.Fatalf("GET /file status=%d body=%s", fileRec.Code, fileRec.Body.String())
	}
	var fileResp struct {
		Success bool `json:"success"`
		Data    struct {
			Path    string `json:"path"`
			Content string `json:"content"`
			EOF     bool   `json:"eof"`
		} `json:"data"`
	}
	_ = json.Unmarshal(fileRec.Body.Bytes(), &fileResp)
	if !fileResp.Success || fileResp.Data.Path != "SKILL.md" || !strings.Contains(fileResp.Data.Content, "云大师画布") || strings.Contains(fileResp.Data.Content, "BeefTV") {
		t.Fatalf("unexpected /file response: %+v", fileResp)
	}

	for _, path := range []string{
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
