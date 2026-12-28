package asset

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"infinite-canvas/backend/internal/model"
	"infinite-canvas/backend/internal/repository"
)

func TestCleanupDetachedUserResourcesProtectsImageHistoryOnlyAndAssetlessCanvasResources(t *testing.T) {
	svc, db, _ := newDeletionDomain(t)
	histOnly := model.Resource{
		ID: "res-hist-only", UserID: "owner", Provider: "local",
		ObjectKey: "users/owner/image/hist-only.png", MimeType: "image/png", Status: model.ResourceStatusReady,
	}
	nodeOnly := model.Resource{
		ID: "res-node-only", UserID: "owner", Provider: "local",
		ObjectKey: "users/owner/image/node-only.png", MimeType: "image/png", Status: model.ResourceStatusReady,
	}
	orphan := model.Resource{
		ID: "res-orphan", UserID: "owner", Provider: "local",
		ObjectKey: "users/owner/image/orphan.png", MimeType: "image/png", Status: model.ResourceStatusReady,
	}
	for _, r := range []model.Resource{histOnly, nodeOnly, orphan} {
		if err := db.Create(&r).Error; err != nil {
			t.Fatal(err)
		}
	}

	// Zero Asset rows exist for res-hist-only or res-node-only: both live only in CanvasProject.PayloadJSON.
	canvasDoc := model.CanvasProject{
		ID: "canvas-hist-gc", UserID: "owner", Title: "History GC", Revision: 1,
		PayloadJSON: `{
			"id":"canvas-hist-gc",
			"title":"History GC",
			"nodes":[{
				"id":"img-1",
				"type":"image",
				"metadata":{
					"storageKey":"resource:res-node-only",
					"content":"/api/resources/res-node-only/file",
					"imageHistory":[
						{"id":"old-task:0","storageKey":"resource:res-hist-only","content":"/api/resources/res-hist-only/file"},
						{"id":"old-task:1","storageKey":"resource:res-node-only","content":"/api/resources/res-node-only/file"}
					]
				}
			}],
			"connections":[]
		}`,
	}
	if err := db.Create(&canvasDoc).Error; err != nil {
		t.Fatal(err)
	}

	if err := svc.CleanupDetachedUserResources("owner", []model.Resource{histOnly, nodeOnly, orphan}); err != nil {
		t.Fatalf("CleanupDetachedUserResources() error = %v", err)
	}

	var remaining []model.Resource
	if err := db.Order("id ASC").Find(&remaining).Error; err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 2 || remaining[0].ID != "res-hist-only" || remaining[1].ID != "res-node-only" {
		t.Fatalf("expected res-hist-only and res-node-only to survive and res-orphan to be deleted, got: %+v", remaining)
	}

	repo := repository.New(db)
	if err := repo.DeleteDetachedResources([]model.Resource{histOnly}, nil); !errors.Is(err, repository.ErrResourceCleanupStillReferenced) {
		t.Fatalf("DeleteDetachedResources(histOnly) = %v, want ErrResourceCleanupStillReferenced", err)
	}
}

func TestDeleteUserAssetRetainsPhysicalResourceWhenReferencedOnlyInCanvasImageHistory(t *testing.T) {
	svc, db, _ := newDeletionDomain(t)
	histRes := model.Resource{
		ID: "res-hist-asset", UserID: "owner", Provider: "local",
		ObjectKey: "users/owner/image/hist-asset.png", MimeType: "image/png", Status: model.ResourceStatusReady,
	}
	if err := db.Create(&histRes).Error; err != nil {
		t.Fatal(err)
	}
	assetRow := model.Asset{
		ID: "asset-hist-1", UserID: "owner", Kind: "image", Title: "历史图",
		PayloadJSON: `{"id":"asset-hist-1","data":{"storageKey":"resource:res-hist-asset","dataUrl":"/api/resources/res-hist-asset/file"}}`,
	}
	if err := db.Create(&assetRow).Error; err != nil {
		t.Fatal(err)
	}
	canvasDoc := model.CanvasProject{
		ID: "canvas-del-asset", UserID: "owner", Title: "Delete Asset Check", Revision: 1,
		PayloadJSON: `{
			"id":"canvas-del-asset",
			"title":"Delete Asset Check",
			"nodes":[{
				"id":"img-1",
				"type":"image",
				"metadata":{
					"imageHistory":[
						{"id":"h1","storageKey":"resource:res-hist-asset","content":"/api/resources/res-hist-asset/file"}
					]
				}
			}],
			"connections":[]
		}`,
	}
	if err := db.Create(&canvasDoc).Error; err != nil {
		t.Fatal(err)
	}

	if err := svc.DeleteUserAssetWithResources("owner", "asset-hist-1"); err != nil {
		t.Fatalf("DeleteUserAssetWithResources() error = %v", err)
	}

	var assetCount int64
	if err := db.Model(&model.Asset{}).Where("id = ?", "asset-hist-1").Count(&assetCount).Error; err != nil {
		t.Fatal(err)
	}
	if assetCount != 0 {
		t.Fatalf("expected Asset row to be deleted, count = %d", assetCount)
	}
	var resCount int64
	if err := db.Model(&model.Resource{}).Where("id = ?", "res-hist-asset").Count(&resCount).Error; err != nil {
		t.Fatal(err)
	}
	if resCount != 1 {
		t.Fatalf("expected Resource row referenced by canvas imageHistory to be retained, count = %d", resCount)
	}
}

func TestCanvasVideoHistoryAndPosterRetainedByGC(t *testing.T) {
	refs, err := CanvasMediaReferences([]byte(`{
		"nodes": [{
			"id": "vid-1",
			"type": "video",
			"metadata": {
				"assetId": "asset-vid-v2",
				"storageKey": "resource:res-vid-v2",
				"content": "/api/resources/res-vid-v2/file",
				"imageHistory": [
					{
						"id": "task-vid-1:0",
						"assetId": "asset-vid-v1",
						"storageKey": "resource:res-vid-v1",
						"content": "/api/resources/res-vid-v1/file",
						"poster": "/api/resources/res-poster-v1/file",
						"duration": 6,
						"mediaType": "video"
					}
				]
			}
		}]
	}`))
	if err != nil {
		t.Fatalf("CanvasMediaReferences() error = %v", err)
	}
	got := make(map[string]bool)
	for _, r := range refs {
		got[r.ResourceID] = true
	}
	for _, want := range []string{"res-vid-v2", "res-vid-v1", "res-poster-v1"} {
		if !got[want] {
			t.Fatalf("expected resource %q to be retained by video history guard, got %+v", want, refs)
		}
	}
}

func TestGuardReplacementCanvasReferencesSkipsUnboundCanvasMediaNodes(t *testing.T) {
	lib, db := newLibraryFixture(t)
	canvasDoc := model.CanvasProject{
		ID: "canvas-unbound-node", UserID: "owner", Title: "Unbound Node", Revision: 1,
		PayloadJSON: `{
			"id":"canvas-unbound-node",
			"title":"Unbound Node",
			"nodes":[{
				"id":"img-unbound",
				"type":"image",
				"metadata":{"storageKey":"resource:res-unbound","content":"/api/resources/res-unbound/file"}
			}],
			"connections":[]
		}`,
	}
	if err := db.Create(&canvasDoc).Error; err != nil {
		t.Fatal(err)
	}
	if err := lib.GuardReplacementCanvasReferences("owner", nil); err != nil {
		t.Fatalf("GuardReplacementCanvasReferences() error = %v, want nil for assetless media node", err)
	}
}

func TestDetachedCleanupRetainsPosterOnlyHistoryResource(t *testing.T) {
	svc, db, rootDir := newDeletionDomain(t)
	posterOnly := model.Resource{
		ID: "res-poster-only", UserID: "owner", Provider: "local",
		ObjectKey: "users/owner/image/poster-only.png", MimeType: "image/png", Status: model.ResourceStatusReady,
	}
	orphan := model.Resource{
		ID: "res-poster-orphan", UserID: "owner", Provider: "local",
		ObjectKey: "users/owner/image/poster-orphan.png", MimeType: "image/png", Status: model.ResourceStatusReady,
	}
	for _, r := range []model.Resource{posterOnly, orphan} {
		if err := db.Create(&r).Error; err != nil {
			t.Fatal(err)
		}
		filePath := filepath.Join(rootDir, "resources", filepath.FromSlash(r.ObjectKey))
		if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filePath, []byte("png-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	canvasDoc := model.CanvasProject{
		ID: "canvas-poster-only", UserID: "owner", Title: "Poster Only GC", Revision: 1,
		PayloadJSON: `{
			"id":"canvas-poster-only",
			"title":"Poster Only GC",
			"nodes":[{
				"id":"vid-1",
				"type":"video",
				"metadata":{
					"content":"/api/resources/res-vid-main/file",
					"storageKey":"resource:res-vid-main",
					"imageHistory":[
						{"id":"v1","mediaType":"video","content":"/api/resources/res-vid-old/file","poster":"/api/resources/res-poster-only/file"}
					]
				}
			}],
			"connections":[]
		}`,
	}
	if err := db.Create(&canvasDoc).Error; err != nil {
		t.Fatal(err)
	}

	if err := svc.CleanupDetachedUserResources("owner", []model.Resource{posterOnly, orphan}); err != nil {
		t.Fatalf("CleanupDetachedUserResources() error = %v", err)
	}

	var remaining []model.Resource
	if err := db.Order("id ASC").Find(&remaining).Error; err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 1 || remaining[0].ID != "res-poster-only" {
		t.Fatalf("expected res-poster-only to survive detached cleanup and res-poster-orphan deleted, got: %+v", remaining)
	}
	posterFile := filepath.Join(rootDir, "resources", filepath.FromSlash(posterOnly.ObjectKey))
	if _, err := os.Stat(posterFile); err != nil {
		t.Fatalf("expected physical file for res-poster-only to remain on disk: %v", err)
	}
	repo := repository.New(db)
	if err := repo.DeleteDetachedResources([]model.Resource{posterOnly}, nil); !errors.Is(err, repository.ErrResourceCleanupStillReferenced) {
		t.Fatalf("DeleteDetachedResources(posterOnly) = %v, want ErrResourceCleanupStillReferenced", err)
	}
}

func TestDetachedCleanupRetainsMaskStorageKeyResource(t *testing.T) {
	svc, db, rootDir := newDeletionDomain(t)
	maskRes := model.Resource{
		ID: "res-mask-only", UserID: "owner", Provider: "local",
		ObjectKey: "users/owner/image/mask-only.png", MimeType: "image/png", Status: model.ResourceStatusReady,
	}
	orphan := model.Resource{
		ID: "res-mask-orphan", UserID: "owner", Provider: "local",
		ObjectKey: "users/owner/image/mask-orphan.png", MimeType: "image/png", Status: model.ResourceStatusReady,
	}
	for _, r := range []model.Resource{maskRes, orphan} {
		if err := db.Create(&r).Error; err != nil {
			t.Fatal(err)
		}
		filePath := filepath.Join(rootDir, "resources", filepath.FromSlash(r.ObjectKey))
		if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filePath, []byte("mask-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	canvasDoc := model.CanvasProject{
		ID: "canvas-mask-only", UserID: "owner", Title: "Mask StorageKey GC", Revision: 1,
		PayloadJSON: `{
			"id":"canvas-mask-only",
			"title":"Mask StorageKey GC",
			"nodes":[{
				"id":"img-1",
				"type":"image",
				"metadata":{
					"content":"/api/resources/res-img-main/file",
					"storageKey":"resource:res-img-main",
					"maskStorageKey":"resource:res-mask-only"
				}
			}],
			"connections":[]
		}`,
	}
	if err := db.Create(&canvasDoc).Error; err != nil {
		t.Fatal(err)
	}

	if err := svc.CleanupDetachedUserResources("owner", []model.Resource{maskRes, orphan}); err != nil {
		t.Fatalf("CleanupDetachedUserResources() error = %v", err)
	}

	var remaining []model.Resource
	if err := db.Order("id ASC").Find(&remaining).Error; err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 1 || remaining[0].ID != "res-mask-only" {
		t.Fatalf("expected res-mask-only to survive detached cleanup and res-mask-orphan deleted, got: %+v", remaining)
	}
	maskFile := filepath.Join(rootDir, "resources", filepath.FromSlash(maskRes.ObjectKey))
	if _, err := os.Stat(maskFile); err != nil {
		t.Fatalf("expected physical file for res-mask-only to remain on disk: %v", err)
	}
	repo := repository.New(db)
	if err := repo.DeleteDetachedResources([]model.Resource{maskRes}, nil); !errors.Is(err, repository.ErrResourceCleanupStillReferenced) {
		t.Fatalf("DeleteDetachedResources(maskRes) = %v, want ErrResourceCleanupStillReferenced", err)
	}
}
