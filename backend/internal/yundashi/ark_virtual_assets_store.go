package yundashi

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxArkSHACacheEntries = 512
	maxArkDeletedIDs      = 500
)

type arkVirtualAssetStore struct {
	mu             sync.Mutex
	loaded         bool
	records        map[string]arkVirtualAssetRecord
	deletedIDs     map[string]int64
	inFlight       map[string]*arkSyncInFlight
	sourceAssetSHA map[string]string
	uploadURLSHA   map[string]string
	lastRefreshAt  map[string]time.Time
}

type arkVirtualAssetsFilePayload struct {
	Records    []arkVirtualAssetRecord `json:"records"`
	DeletedIDs map[string]int64        `json:"deletedIds,omitempty"`
}

func (st *arkVirtualAssetStore) isArkAssetDeletedLocked(userID int, arkAssetID string) bool {
	if userID == 0 || strings.TrimSpace(arkAssetID) == "" || len(st.deletedIDs) == 0 {
		return false
	}
	_, ok := st.deletedIDs[arkUserScopedKey(userID, strings.TrimSpace(arkAssetID))]
	return ok
}

func (st *arkVirtualAssetStore) clearArkAssetDeletedLocked(userID int, arkAssetID string) {
	if userID == 0 || strings.TrimSpace(arkAssetID) == "" || len(st.deletedIDs) == 0 {
		return
	}
	delete(st.deletedIDs, arkUserScopedKey(userID, strings.TrimSpace(arkAssetID)))
}

func (st *arkVirtualAssetStore) pruneDeletedIDsLocked() {
	for len(st.deletedIDs) > maxArkDeletedIDs {
		oldestKey := ""
		var oldestTS int64
		first := true
		for k, ts := range st.deletedIDs {
			if first || ts < oldestTS || (ts == oldestTS && k < oldestKey) {
				oldestKey = k
				oldestTS = ts
				first = false
			}
		}
		if oldestKey == "" {
			break
		}
		delete(st.deletedIDs, oldestKey)
	}
}

var (
	arkVirtualStoresMu sync.Mutex
	arkVirtualStores   = make(map[*Bridge]*arkVirtualAssetStore)
)

func (b *Bridge) arkStore() *arkVirtualAssetStore {
	arkVirtualStoresMu.Lock()
	defer arkVirtualStoresMu.Unlock()
	st, ok := arkVirtualStores[b]
	if !ok {
		st = &arkVirtualAssetStore{
			records:        make(map[string]arkVirtualAssetRecord),
			deletedIDs:     make(map[string]int64),
			inFlight:       make(map[string]*arkSyncInFlight),
			sourceAssetSHA: make(map[string]string),
			uploadURLSHA:   make(map[string]string),
			lastRefreshAt:  make(map[string]time.Time),
		}
		arkVirtualStores[b] = st
	}
	return st
}

func arkUserScopedKey(userID int, key string) string {
	return strconv.Itoa(userID) + ":" + key
}

func (b *Bridge) rememberSourceAssetSHA256(sourceAssetID, sha string) {
	userID := b.currentUserID()
	id := strings.TrimSpace(sourceAssetID)
	s := strings.ToLower(strings.TrimSpace(sha))
	if userID == 0 || id == "" || s == "" {
		return
	}
	st := b.arkStore()
	st.mu.Lock()
	if st.sourceAssetSHA == nil {
		st.sourceAssetSHA = make(map[string]string)
	}
	if len(st.sourceAssetSHA) >= maxArkSHACacheEntries {
		clear(st.sourceAssetSHA)
	}
	st.sourceAssetSHA[arkUserScopedKey(userID, id)] = s
	st.mu.Unlock()
}

func (b *Bridge) lookupSourceAssetSHA256(sourceAssetID string) string {
	userID := b.currentUserID()
	id := strings.TrimSpace(sourceAssetID)
	if userID == 0 || id == "" {
		return ""
	}
	st := b.arkStore()
	st.mu.Lock()
	s := st.sourceAssetSHA[arkUserScopedKey(userID, id)]
	st.mu.Unlock()
	return s
}

func (b *Bridge) rememberUploadURLSHA256(contentURL, sha string) {
	userID := b.currentUserID()
	norm := normalizeArkSourceURL(contentURL)
	s := strings.ToLower(strings.TrimSpace(sha))
	if userID == 0 || norm == "" || s == "" {
		return
	}
	st := b.arkStore()
	st.mu.Lock()
	if st.uploadURLSHA == nil {
		st.uploadURLSHA = make(map[string]string)
	}
	if len(st.uploadURLSHA) >= maxArkSHACacheEntries {
		clear(st.uploadURLSHA)
	}
	st.uploadURLSHA[arkUserScopedKey(userID, norm)] = s
	st.mu.Unlock()
}

func (b *Bridge) lookupUploadURLSHA256(rawURL string) string {
	userID := b.currentUserID()
	norm := normalizeArkSourceURL(rawURL)
	if userID == 0 || norm == "" {
		return ""
	}
	st := b.arkStore()
	st.mu.Lock()
	s := st.uploadURLSHA[arkUserScopedKey(userID, norm)]
	st.mu.Unlock()
	return s
}

func (b *Bridge) arkVirtualAssetsPath() string {
	if strings.TrimSpace(b.dataDir) == "" {
		return ""
	}
	return filepath.Join(b.dataDir, arkVirtualAssetsFileName)
}

func (b *Bridge) ensureArkStoreLoadedLocked(st *arkVirtualAssetStore) {
	if st.loaded {
		return
	}
	st.loaded = true
	p := b.arkVirtualAssetsPath()
	if p == "" {
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var payload arkVirtualAssetsFilePayload
	if err := json.Unmarshal(raw, &payload); err == nil && (payload.Records != nil || len(payload.DeletedIDs) > 0) {
		for _, rec := range payload.Records {
			if rec.Key == "" {
				continue
			}
			st.records[arkRecordMapKey(rec.UserID, rec.Model, rec.Key)] = rec
		}
		if st.deletedIDs == nil {
			st.deletedIDs = make(map[string]int64)
		}
		for k, ts := range payload.DeletedIDs {
			if strings.TrimSpace(k) != "" {
				st.deletedIDs[k] = ts
			}
		}
		st.pruneDeletedIDsLocked()
		return
	}
	var list []arkVirtualAssetRecord
	if err := json.Unmarshal(raw, &list); err != nil {
		return
	}
	for _, rec := range list {
		if rec.Key == "" {
			continue
		}
		st.records[arkRecordMapKey(rec.UserID, rec.Model, rec.Key)] = rec
	}
}

func (b *Bridge) persistArkStoreLocked(st *arkVirtualAssetStore) error {
	p := b.arkVirtualAssetsPath()
	if p == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	list := make([]arkVirtualAssetRecord, 0, len(st.records))
	for _, rec := range st.records {
		list = append(list, rec)
	}
	var (
		raw []byte
		err error
	)
	if len(st.deletedIDs) > 0 {
		raw, err = json.MarshalIndent(arkVirtualAssetsFilePayload{
			Records:    list,
			DeletedIDs: st.deletedIDs,
		}, "", "  ")
	} else {
		raw, err = json.MarshalIndent(list, "", "  ")
	}
	if err != nil {
		return err
	}
	return atomicWriteFile(p, raw, 0o600)
}

func (b *Bridge) upsertArkRecord(rec arkVirtualAssetRecord) {
	b.upsertArkRecordWithRevive(rec, false)
}

func (b *Bridge) upsertArkRecordWithRevive(rec arkVirtualAssetRecord, allowRevive bool) {
	st := b.arkStore()
	st.mu.Lock()
	defer st.mu.Unlock()
	b.ensureArkStoreLoadedLocked(st)
	if rec.ArkAssetID != "" && st.isArkAssetDeletedLocked(rec.UserID, rec.ArkAssetID) {
		if !allowRevive {
			return
		}
		st.clearArkAssetDeletedLocked(rec.UserID, rec.ArkAssetID)
	}
	rec.UpdatedAt = time.Now().Unix()
	st.records[arkRecordMapKey(rec.UserID, rec.Model, rec.Key)] = rec
	if err := b.persistArkStoreLocked(st); err != nil {
		log.Printf("[yundashi] persist ark virtual assets failed: %v", err)
	}
}

func (b *Bridge) deleteArkRecordByAssetID(userID int, arkAssetID string) bool {
	targetID := strings.TrimSpace(arkAssetID)
	if userID == 0 || targetID == "" {
		return false
	}
	st := b.arkStore()
	st.mu.Lock()
	defer st.mu.Unlock()
	b.ensureArkStoreLoadedLocked(st)
	deleted := false
	for k, rec := range st.records {
		if rec.UserID == userID && strings.TrimSpace(rec.ArkAssetID) == targetID {
			delete(st.records, k)
			deleted = true
		}
	}
	if st.deletedIDs == nil {
		st.deletedIDs = make(map[string]int64)
	}
	tombstoneKey := arkUserScopedKey(userID, targetID)
	_, alreadyTombstoned := st.deletedIDs[tombstoneKey]
	st.deletedIDs[tombstoneKey] = time.Now().Unix()
	st.pruneDeletedIDsLocked()
	if deleted || !alreadyTombstoned {
		if err := b.persistArkStoreLocked(st); err != nil {
			log.Printf("[yundashi] persist ark virtual assets failed: %v", err)
		}
	}
	return deleted
}

func (b *Bridge) reconcileSourceAssetArkChannel(userID int, sourceAssetID, sourceURL, name, assetType, arkAssetID, arkStatus, arkError string) {
	sid := strings.TrimSpace(sourceAssetID)
	if userID == 0 || sid == "" {
		return
	}
	st := b.arkStore()
	st.mu.Lock()
	defer st.mu.Unlock()
	b.ensureArkStoreLoadedLocked(st)

	if arkAssetID != "" && (arkStatus == "Active" || arkStatus == "Processing") {
		if st.isArkAssetDeletedLocked(userID, arkAssetID) {
			return
		}
		normURL := normalizeArkSourceURL(sourceURL)
		existingKey := ""
		var existing arkVirtualAssetRecord
		for k, rec := range st.records {
			if rec.UserID != userID {
				continue
			}
			if rec.SourceAssetID == sid || (normURL != "" && normalizeArkSourceURL(rec.SourceURL) == normURL) {
				existingKey = k
				existing = rec
				break
			}
		}
		recKey := existing.Key
		if recKey == "" {
			recKey = "src:" + sid
		}
		recModel := existing.Model
		if recModel == "" {
			recModel = arkDefaultVideoModel
		}
		recSHA := existing.SHA256
		if recSHA == "" {
			recSHA = st.sourceAssetSHA[arkUserScopedKey(userID, sid)]
		}
		if existingKey != "" && (existing.Origin == "" || existing.Origin == arkOriginDesktopUpload) && existing.Status == "Active" && existing.ArkAssetID != "" && existing.ArkAssetID != arkAssetID {
			return
		}
		nextOrigin := arkOriginServerChannel
		if existingKey != "" && (existing.Origin == "" || existing.Origin == arkOriginDesktopUpload) {
			nextOrigin = existing.Origin
		}
		mapKey := existingKey
		if mapKey == "" {
			mapKey = arkRecordMapKey(userID, recModel, recKey)
		}
		nextRec := arkVirtualAssetRecord{
			UserID:        userID,
			Model:         recModel,
			Origin:        nextOrigin,
			Key:           recKey,
			SHA256:        recSHA,
			SourceAssetID: sid,
			SourceURL:     sourceURL,
			ArkAssetID:    arkAssetID,
			Name:          name,
			AssetType:     assetType,
			Status:        arkStatus,
			Error:         arkError,
			UpdatedAt:     time.Now().Unix(),
		}
		if existingKey != "" &&
			existing.ArkAssetID == nextRec.ArkAssetID &&
			existing.Status == nextRec.Status &&
			existing.Error == nextRec.Error &&
			existing.SourceURL == nextRec.SourceURL &&
			existing.Origin == nextRec.Origin &&
			existing.SourceAssetID == nextRec.SourceAssetID &&
			existing.SHA256 == nextRec.SHA256 {
			return
		}
		st.records[mapKey] = nextRec
		if err := b.persistArkStoreLocked(st); err != nil {
			log.Printf("[yundashi] persist ark virtual assets failed: %v", err)
		}
		return
	}

	// Reverse cleanup: only remove server_channel Active records when server channels
	// no longer have an Active ark record; never delete desktop_upload (or legacy empty Origin) records.
	deleted := false
	for k, rec := range st.records {
		if rec.UserID == userID && rec.SourceAssetID == sid && rec.Status == "Active" && rec.Origin == arkOriginServerChannel {
			delete(st.records, k)
			deleted = true
		}
	}
	if deleted {
		if err := b.persistArkStoreLocked(st); err != nil {
			log.Printf("[yundashi] persist ark virtual assets failed: %v", err)
		}
	}
}
