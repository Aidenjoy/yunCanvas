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

const maxArkSHACacheEntries = 512

type arkVirtualAssetStore struct {
	mu             sync.Mutex
	loaded         bool
	records        map[string]arkVirtualAssetRecord
	inFlight       map[string]*arkSyncInFlight
	sourceAssetSHA map[string]string
	uploadURLSHA   map[string]string
	lastRefreshAt  map[string]time.Time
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
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func (b *Bridge) upsertArkRecord(rec arkVirtualAssetRecord) {
	st := b.arkStore()
	st.mu.Lock()
	defer st.mu.Unlock()
	b.ensureArkStoreLoadedLocked(st)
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
	if deleted {
		if err := b.persistArkStoreLocked(st); err != nil {
			log.Printf("[yundashi] persist ark virtual assets failed: %v", err)
		}
	}
	return deleted
}
