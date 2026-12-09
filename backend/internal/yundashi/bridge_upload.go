package yundashi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
)

type uploadTicket struct {
	ID         string
	Token      string
	Kind       string
	Purpose    string
	Bytes      int64
	SHA256     string
	Mime       string
	ContentURL string
}

func (b *Bridge) handleUploadCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind    string `json:"kind"`
		Purpose string `json:"purpose"`
		Bytes   int64  `json:"bytes"`
		SHA256  string `json:"sha256"`
		Mime    string `json:"mime"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}

	id := randomHex(12)
	token := randomHex(16)
	t := &uploadTicket{
		ID:      id,
		Token:   token,
		Kind:    req.Kind,
		Purpose: req.Purpose,
		Bytes:   req.Bytes,
		SHA256:  req.SHA256,
		Mime:    req.Mime,
	}
	b.mu.Lock()
	b.uploads[id] = t
	b.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"ticket":           id + "." + token,
		"upload_url":       fmt.Sprintf("%s/v1/media/uploads/%s/data?token=%s", b.origin, id, token),
		"upload_method":    "PUT",
		"required_headers": map[string]string{},
	})
}

func (b *Bridge) handleUploadData(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	token := strings.TrimSpace(r.URL.Query().Get("token"))

	b.mu.RLock()
	t := b.uploads[id]
	b.mu.RUnlock()
	if t == nil || token == "" || t.Token != token {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid upload ticket"})
		return
	}

	data, err := io.ReadAll(io.LimitReader(r.Body, 100<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "read body failed"})
		return
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	ext := ".bin"
	if strings.Contains(t.Mime, "png") {
		ext = ".png"
	} else if strings.Contains(t.Mime, "jpeg") || strings.Contains(t.Mime, "jpg") {
		ext = ".jpg"
	} else if strings.Contains(t.Mime, "mp4") {
		ext = ".mp4"
	}
	part, err := mw.CreateFormFile("file", id+ext)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if _, err := part.Write(data); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	_ = mw.Close()

	resp, err := b.doUserAuthRequestWithClient(r.Context(), b.uploadHTTPClient(), http.MethodPost, "/pg/files/upload", mw.FormDataContentType(), buf.Bytes())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": fmt.Sprintf("utoken upload returned %d", resp.StatusCode)})
		return
	}

	var upResp struct {
		ID         string `json:"id"`
		ContentURL string `json:"content_url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&upResp); err != nil || upResp.ContentURL == "" {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "utoken upload missing content_url"})
		return
	}

	b.mu.Lock()
	t.ContentURL = upResp.ContentURL
	b.mu.Unlock()

	w.WriteHeader(http.StatusOK)
}

func (b *Bridge) handleUploadComplete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ticket string `json:"ticket"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	id, token, _ := strings.Cut(req.Ticket, ".")

	b.mu.Lock()
	t := b.uploads[id]
	if t != nil && t.Token == token {
		delete(b.uploads, id)
	} else {
		t = nil
	}
	b.mu.Unlock()

	if t == nil || t.ContentURL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid or incomplete upload ticket"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"url":    t.ContentURL,
		"kind":   t.Kind,
		"mime":   t.Mime,
		"bytes":  t.Bytes,
		"sha256": t.SHA256,
	})
}

func (b *Bridge) handleUploadResume(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ticket string `json:"ticket"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	id, token, _ := strings.Cut(req.Ticket, ".")

	b.mu.RLock()
	t := b.uploads[id]
	b.mu.RUnlock()
	if t == nil || t.Token != token {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "ticket not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ticket":           req.Ticket,
		"upload_url":       fmt.Sprintf("%s/v1/media/uploads/%s/data?token=%s", b.origin, id, token),
		"upload_method":    "PUT",
		"required_headers": map[string]string{},
	})
}

func (b *Bridge) handleUploadAbort(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ticket string `json:"ticket"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	id, _, _ := strings.Cut(req.Ticket, ".")
	b.mu.Lock()
	delete(b.uploads, id)
	b.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}
