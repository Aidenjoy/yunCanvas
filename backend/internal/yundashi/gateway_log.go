package yundashi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	defaultGatewayLogMaxBytes = 5 * 1024 * 1024 // 5MB
	gatewayLogReqLimit        = 2048
	gatewayLogRespErrLimit    = 2048
	gatewayLogRespOKLimit     = 512
)

var (
	sensitiveQueryKey = map[string]bool{
		"token":           true,
		"access_token":    true,
		"refresh_token":   true,
		"api_key":         true,
		"apikey":          true,
		"secret":          true,
		"password":        true,
		"authorization":   true,
		"signature":       true,
		"x-tos-signature": true,
	}
	sensitiveJSONKeyRe = regexp.MustCompile(`(?i)("(?:authorization|cookie|set-cookie|token|access_token|refresh_token|api_key|apikey|secret|password)"\s*:\s*")([^"]*)(")`)
	bearerTokenRe      = regexp.MustCompile(`(?i)(Bearer\s+)[A-Za-z0-9._\-+/=]{8,}`)
	skTokenRe          = regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{6,}\b`)
)

type gatewayLogEntry struct {
	TS         string `json:"ts"`
	Method     string `json:"method"`
	URL        string `json:"url"`
	Status     int    `json:"status"`
	DurationMs int64  `json:"durationMs"`
	AuthKind   string `json:"authKind"`
	RequestID  string `json:"requestId,omitempty"`
	Error      string `json:"error,omitempty"`
	ReqBody    string `json:"reqBody,omitempty"`
	RespBody   string `json:"respBody,omitempty"`
}

type gatewayLogger struct {
	mu       sync.Mutex
	path     string
	prevPath string
	maxBytes int64
}

func newGatewayLogger(dataDir string) *gatewayLogger {
	dir := filepath.Join(dataDir, "logs")
	return &gatewayLogger{
		path:     filepath.Join(dir, "gateway-upstream.jsonl"),
		prevPath: filepath.Join(dir, "gateway-upstream.prev.jsonl"),
		maxBytes: defaultGatewayLogMaxBytes,
	}
}

func (l *gatewayLogger) write(entry gatewayLogEntry) {
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	line = append(line, '\n')

	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
		return
	}
	if l.maxBytes > 0 {
		if info, err := os.Stat(l.path); err == nil && info.Size()+int64(len(line)) > l.maxBytes {
			_ = os.Remove(l.prevPath)
			_ = os.Rename(l.path, l.prevPath)
		}
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(line)
	_ = f.Close()
}

type gatewayLogRoundTripper struct {
	base   http.RoundTripper
	logger *gatewayLogger
}

func (b *Bridge) upstreamTransport() http.RoundTripper {
	if b == nil || !b.contract.EffectiveGatewayDebugLog() || strings.TrimSpace(b.dataDir) == "" {
		return http.DefaultTransport
	}
	return &gatewayLogRoundTripper{
		base:   http.DefaultTransport,
		logger: newGatewayLogger(b.dataDir),
	}
}

func (rt *gatewayLogRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	authKind := detectAuthKind(req.Header)
	reqBody := ""
	if req.Body != nil && shouldLogBodyContentType(req.Header.Get("Content-Type"), 0) {
		peek, restored := peekAndRestoreBody(req.Body, gatewayLogReqLimit)
		req.Body = restored
		if len(peek) > 0 {
			reqBody = redactGatewayText(string(peek))
		}
	}

	base := rt.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	entry := gatewayLogEntry{
		TS:         start.UTC().Format("2006-01-02T15:04:05.000Z07:00"),
		Method:     req.Method,
		URL:        redactGatewayURL(req.URL),
		DurationMs: time.Since(start).Milliseconds(),
		AuthKind:   authKind,
		ReqBody:    reqBody,
	}
	if err != nil {
		entry.Error = redactGatewayText(err.Error())
		rt.logger.write(entry)
		return nil, err
	}
	entry.Status = resp.StatusCode
	if rid := resp.Header.Get("X-Request-Id"); rid != "" {
		entry.RequestID = rid
	} else if tid := resp.Header.Get("X-Trace-Id"); tid != "" {
		entry.RequestID = tid
	}
	if resp.Body != nil && shouldLogBodyContentType(resp.Header.Get("Content-Type"), resp.StatusCode) {
		limit := gatewayLogRespOKLimit
		if resp.StatusCode >= 400 {
			limit = gatewayLogRespErrLimit
		}
		peek, restored := peekAndRestoreBody(resp.Body, limit)
		resp.Body = restored
		if len(peek) > 0 {
			entry.RespBody = redactGatewayText(string(peek))
		}
	}
	rt.logger.write(entry)
	return resp, nil
}

type restoreReadCloser struct {
	reader io.Reader
	closer io.Closer
}

func (r *restoreReadCloser) Read(p []byte) (int, error) { return r.reader.Read(p) }
func (r *restoreReadCloser) Close() error               { return r.closer.Close() }

func peekAndRestoreBody(body io.ReadCloser, limit int) ([]byte, io.ReadCloser) {
	peek, err := io.ReadAll(io.LimitReader(body, int64(limit)))
	if err != nil && len(peek) == 0 {
		return nil, body
	}
	return peek, &restoreReadCloser{
		reader: io.MultiReader(bytes.NewReader(peek), body),
		closer: body,
	}
}

func shouldLogBodyContentType(ct string, status int) bool {
	low := strings.ToLower(strings.TrimSpace(ct))
	if strings.HasPrefix(low, "image/") ||
		strings.HasPrefix(low, "video/") ||
		strings.HasPrefix(low, "audio/") ||
		strings.HasPrefix(low, "application/zip") ||
		strings.HasPrefix(low, "application/octet-stream") ||
		strings.HasPrefix(low, "multipart/form-data") {
		return false
	}
	if status >= 400 {
		return true
	}
	if low == "" {
		return true
	}
	return strings.Contains(low, "json") || strings.HasPrefix(low, "text/") || strings.Contains(low, "xml") || strings.Contains(low, "form-urlencoded")
}

func detectAuthKind(h http.Header) string {
	if auth := strings.TrimSpace(h.Get("Authorization")); auth != "" {
		if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			return "bearer"
		}
		return "api_key"
	}
	if strings.TrimSpace(h.Get("X-Api-Key")) != "" {
		return "api_key"
	}
	if strings.TrimSpace(h.Get("Cookie")) != "" {
		return "cookie"
	}
	return "none"
}

func redactGatewayURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	clone := *u
	if clone.RawQuery != "" {
		q := clone.Query()
		for key := range q {
			if sensitiveQueryKey[strings.ToLower(key)] {
				q.Set(key, "***")
			}
		}
		clone.RawQuery = q.Encode()
	}
	return clone.String()
}

func redactGatewayText(s string) string {
	s = sensitiveJSONKeyRe.ReplaceAllString(s, `${1}***${3}`)
	s = bearerTokenRe.ReplaceAllString(s, `${1}***`)
	s = skTokenRe.ReplaceAllString(s, `sk-***`)
	return s
}
