package yundashi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
)

func (b *Bridge) handleProxy(w http.ResponseWriter, r *http.Request) {
	modelName, is4K := peekModelAnd4K(r)
	skKey, err := b.keys.ResolveKeyForRequest(r.Context(), r.URL.Path, modelName, is4K)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}

	target, err := url.Parse(b.contract.UtokenBaseURL)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "invalid utokenBaseUrl"})
		return
	}

	proxy := &httputil.ReverseProxy{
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
	if r.Body == nil || r.Method == http.MethodGet || r.Method == http.MethodHead {
		return "", false
	}
	const maxPeek = 64 << 10
	head := make([]byte, maxPeek)
	n, err := io.ReadFull(r.Body, head)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", false
	}
	head = head[:n]
	r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(head), r.Body))

	var body struct {
		Model      string `json:"model"`
		Resolution string `json:"resolution"`
	}
	if json.Unmarshal(head, &body) != nil {
		return "", false
	}
	return strings.TrimSpace(body.Model), strings.EqualFold(strings.TrimSpace(body.Resolution), "4k")
}
