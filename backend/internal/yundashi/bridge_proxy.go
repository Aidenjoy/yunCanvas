package yundashi

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
)

func (b *Bridge) handleProxy(w http.ResponseWriter, r *http.Request) {
	modelName, is4K := peekModelAnd4K(r)
	skKey, err := b.keys.ResolveKeyForProxy(r.Context(), r.Method, r.URL.Path, modelName, is4K)
	if err != nil {
		log.Printf("[yundashi] proxy key unavailable: path=%s model=%s err=%v", r.URL.Path, modelName, err)
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}

	target, err := url.Parse(b.contract.EffectiveBaseURL())
	if err != nil || target.Scheme == "" || target.Host == "" {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "invalid canvasBaseUrl"})
		return
	}

	proxy := &httputil.ReverseProxy{
		Transport:     b.upstreamTransport(),
		FlushInterval: -1, // Unbuffered SSE / streaming passthrough
		Director: func(req *http.Request) {
			req.URL.Scheme = target.Scheme
			req.URL.Host = target.Host
			req.Host = target.Host
			req.Header.Set("Authorization", "Bearer "+skKey)
		},
	}
	proxy.ServeHTTP(w, r)
}

func peekModelAnd4K(r *http.Request) (string, bool) {
	if r.Body == nil || r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodDelete {
		if r.URL != nil {
			return strings.TrimSpace(r.URL.Query().Get("model")), false
		}
		return "", false
	}
	const maxPeek = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxPeek))
	if err != nil {
		return "", false
	}
	r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(raw), r.Body))

	var body struct {
		Model      string `json:"model"`
		Resolution string `json:"resolution"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return "", false
	}
	return strings.TrimSpace(body.Model), strings.EqualFold(strings.TrimSpace(body.Resolution), "4k")
}
