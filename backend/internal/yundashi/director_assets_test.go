package yundashi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestListDirectorProjectsAndAssetsUnauthenticated(t *testing.T) {
	b := newTestBridge(t, "http://127.0.0.1:1", nil)
	proj, err := b.ListDirectorProjects(context.Background())
	if err != nil || proj.Authenticated || proj.Reason != "unauthenticated" || len(proj.Items) != 0 {
		t.Fatalf("unexpected projects result: %+v err=%v", proj, err)
	}
	assets, err := b.ListDirectorAssets(context.Background(), "1", "all", "")
	if err != nil || assets.Authenticated || assets.Reason != "unauthenticated" || len(assets.Items) != 0 {
		t.Fatalf("unexpected assets result: %+v err=%v", assets, err)
	}
}

func TestListDirectorProjectsAndAssetsWith401Retry(t *testing.T) {
	var projCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/desktop-auth/session":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "fresh", Path: "/"})
			w.WriteHeader(http.StatusOK)
		case "/api/director/project/list":
			if projCalls.Add(1) == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"list": []map[string]any{
						{"id": 10, "title": "赛博短剧", "category": "drama", "thumbnail": "https://cdn.example.com/p10.png"},
					},
				},
			})
		case "/api/director/character/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"list": []map[string]any{
						{"id": 1, "projectId": 10, "name": "林风", "role": "主角", "prompt": "风衣少年", "imageUrl": "https://cdn.example.com/c1.png"},
					},
				},
			})
		case "/api/director/scene/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"list": []map[string]any{
						{"id": 2, "projectId": 10, "location": "霓虹天台", "time": "夜", "prompt": "雨夜天台", "imageUrl": "https://cdn.example.com/s2.png"},
					},
				},
			})
		case "/api/director/prop/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"list": []map[string]any{
						{"id": 3, "projectId": 10, "name": "机械怀表", "type": "关键道具", "prompt": "黄铜齿轮", "imageUrl": "https://cdn.example.com/p3.png"},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	b := newTestBridge(t, srv.URL, &persistedSession{DesktopToken: "dt-1", UserID: 7})
	proj, err := b.ListDirectorProjects(context.Background())
	if err != nil || !proj.Authenticated || len(proj.Items) != 1 || proj.Items[0].ID != "10" {
		t.Fatalf("ListDirectorProjects = (%+v, %v)", proj, err)
	}

	all, err := b.ListDirectorAssets(context.Background(), "10", "all", "")
	if err != nil || !all.Authenticated || len(all.Items) != 3 {
		t.Fatalf("ListDirectorAssets(all) = (%+v, %v)", all, err)
	}
	if all.Items[1].Category != "scene" || all.Items[1].Name != "霓虹天台 (夜)" {
		t.Fatalf("unexpected scene normalization: %+v", all.Items[1])
	}

	filtered, err := b.ListDirectorAssets(context.Background(), "10", "prop", "怀表")
	if err != nil || len(filtered.Items) != 1 || filtered.Items[0].ID != "prop:3" {
		t.Fatalf("ListDirectorAssets(prop, 怀表) = (%+v, %v)", filtered, err)
	}
}
