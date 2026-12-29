package yundashi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

const (
	// uploadForwardAttempts 是参考素材直传转发的总尝试次数（首次 + 1 次短退避重试）。
	// 4xx 是确定性拒绝，不重试；只有 5xx / 408 / 429 与临时断连才值得再试一次，
	// 否则三次各拖数秒会把一次上传失败放大成十几秒的等待。
	uploadForwardAttempts = 2
	uploadForwardBackoff  = 150 * time.Millisecond

	// maxUploadTicketBytes 与 handleUploadData 的读取上限保持一致：超限必须显式
	// 拒绝，而不是 LimitReader 静默截断后把半张图当成完整素材传给上游。
	maxUploadTicketBytes = 100 << 20
	// uploadTicketTTL 是票据寿命：直传（百 MB 级）通常在分钟级完成，30 分钟足够，
	// 过期即清理，避免 uploads map 只增不减。
	uploadTicketTTL = 30 * time.Minute
	// maxUploadTickets 限制内存里同时存在的票据数量。
	maxUploadTickets = 64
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
	CreatedAt  time.Time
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
		ID:        id,
		Token:     token,
		Kind:      req.Kind,
		Purpose:   req.Purpose,
		Bytes:     req.Bytes,
		SHA256:    strings.ToLower(strings.TrimSpace(req.SHA256)),
		Mime:      req.Mime,
		CreatedAt: time.Now(),
	}
	b.mu.Lock()
	if b.uploads == nil {
		b.uploads = make(map[string]*uploadTicket)
	}
	b.pruneUploadTicketsLocked(time.Now())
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

	ticket, ok := b.lookupUploadTicket(id, token)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, uploadIncompleteFailure("上传票据无效或已过期，请重新创建上传"))
		return
	}

	data, err := io.ReadAll(io.LimitReader(r.Body, maxUploadTicketBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, uploadStorageFailure("读取上传数据失败，请重试"))
		return
	}
	if len(data) > maxUploadTicketBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, uploadIncompleteFailure(
			fmt.Sprintf("参考素材超过 %d MB 上限，已拒绝上传", maxUploadTicketBytes>>20)))
		return
	}
	if len(data) == 0 {
		writeJSON(w, http.StatusBadRequest, uploadIncompleteFailure("上传内容为空，请重新上传参考素材"))
		return
	}
	if ticket.Bytes > 0 && int64(len(data)) != ticket.Bytes {
		writeJSON(w, http.StatusBadRequest, uploadIncompleteFailure(fmt.Sprintf(
			"上传字节数与声明不一致（声明 %d，实际 %d），已拒绝上传", ticket.Bytes, len(data))))
		return
	}
	sum := sha256.Sum256(data)
	actualSHA := hex.EncodeToString(sum[:])
	if ticket.SHA256 != "" && !strings.EqualFold(actualSHA, ticket.SHA256) {
		writeJSON(w, http.StatusBadRequest, uploadIncompleteFailure("上传内容摘要与声明不一致，已拒绝上传"))
		return
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	ext := ".bin"
	if strings.Contains(ticket.Mime, "png") {
		ext = ".png"
	} else if strings.Contains(ticket.Mime, "jpeg") || strings.Contains(ticket.Mime, "jpg") {
		ext = ".jpg"
	} else if strings.Contains(ticket.Mime, "mp4") {
		ext = ".mp4"
	}
	part, err := mw.CreateFormFile("file", id+ext)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, uploadStorageFailure("组装上传请求失败"))
		return
	}
	if _, err := part.Write(data); err != nil {
		writeJSON(w, http.StatusInternalServerError, uploadStorageFailure("组装上传请求失败"))
		return
	}
	_ = mw.Close()

	outcome := b.forwardUploadToUserAuth(r.Context(), mw.FormDataContentType(), buf.Bytes())
	status, respBody, err := outcome.Status, outcome.Body, outcome.Err
	if err != nil && status == 0 {
		// 连接层失败（超时/重置）不等于参数错误：保留「存储直传失败」语义，
		// 让桌面端按临时失败处理，而不是把 complete 的 400 当成 invalid_params。
		writeJSON(w, http.StatusBadGateway, uploadStorageFailure(fmt.Sprintf(
			"存储直传失败：连接上游超时或中断（已尝试 %d 次，耗时 %s），请稍后重试",
			outcome.Attempts, formatUploadDuration(outcome.Duration))))
		return
	}
	if status != http.StatusOK {
		if status == 0 {
			status = http.StatusBadGateway
		}
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			log.Printf("[yundashi] upload auth failed: path=/pg/files/upload status=%d", status)
			code := "upstream_unauthorized"
			if status == http.StatusForbidden {
				code = "upstream_forbidden"
			}
			msg := "托管服务登录状态已失效，请重新登录后再上传参考素材"
			writeJSON(w, status, map[string]any{
				"error": map[string]any{
					"code":         code,
					"category":     "auth",
					"message":      msg,
					"user_message": msg,
				},
			})
			return
		}
		// 上游状态码非 200：透传真实状态，并在文案里带上尝试次数与耗时，
		// 便于直接区分「网关 502」和「上游拒单」两类失败。
		writeJSON(w, status, uploadStorageFailure(fmt.Sprintf(
			"存储直传失败（HTTP %d，已尝试 %d 次，耗时 %s）",
			status, outcome.Attempts, formatUploadDuration(outcome.Duration))))
		return
	}

	var upResp struct {
		ID         string `json:"id"`
		ContentURL string `json:"content_url"`
	}
	if err := json.Unmarshal(respBody, &upResp); err != nil || upResp.ContentURL == "" {
		// 上游 200 但没给素材地址：存储侧已经回包，缺的是响应契约，单独一类文案，
		// 避免和网关失败混在一起排查。
		writeJSON(w, http.StatusBadGateway, uploadStorageFailure(fmt.Sprintf(
			"存储直传失败：上游未返回素材地址（HTTP 200，耗时 %s）",
			formatUploadDuration(outcome.Duration))))
		return
	}

	b.mu.Lock()
	if live := b.uploads[id]; live != nil && live.Token == ticket.Token {
		live.ContentURL = upResp.ContentURL
		if live.SHA256 == "" {
			live.SHA256 = actualSHA
		}
	}
	b.mu.Unlock()
	b.rememberUploadURLSHA256(upResp.ContentURL, actualSHA)

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"success":true}`))
}

func (b *Bridge) handleUploadComplete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ticket string `json:"ticket"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	id, token, _ := strings.Cut(req.Ticket, ".")

	ticket, ok := b.lookupUploadTicket(id, token)
	if !ok {
		writeJSON(w, http.StatusBadRequest, uploadIncompleteFailure("上传票据无效或已失效，请重新上传参考素材"))
		return
	}

	b.mu.Lock()
	contentURL := ""
	if live := b.uploads[id]; live != nil && live.Token == token {
		contentURL = live.ContentURL
		if contentURL != "" {
			// 只有真正拿到素材地址才消耗票据；直传失败时保留票据，
			// 桌面端补传成功后还能再次 complete，而不是被一次失败彻底锁死。
			delete(b.uploads, id)
		}
	}
	b.mu.Unlock()

	if contentURL == "" {
		writeJSON(w, http.StatusBadRequest, uploadIncompleteFailure("参考素材尚未完成直传，请重试"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"url":    contentURL,
		"kind":   ticket.Kind,
		"mime":   ticket.Mime,
		"bytes":  ticket.Bytes,
		"sha256": ticket.SHA256,
	})
}

func (b *Bridge) handleUploadResume(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ticket string `json:"ticket"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	id, token, _ := strings.Cut(req.Ticket, ".")

	if _, ok := b.lookupUploadTicket(id, token); !ok {
		writeJSON(w, http.StatusNotFound, uploadIncompleteFailure("上传票据无效或已过期，请重新创建上传"))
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
	id, token, _ := strings.Cut(req.Ticket, ".")
	if _, ok := b.lookupUploadTicket(id, token); !ok {
		// 没有合法 token 就不能删别人的票据。
		writeJSON(w, http.StatusNotFound, uploadIncompleteFailure("上传票据无效或已过期"))
		return
	}
	b.mu.Lock()
	if live := b.uploads[id]; live != nil && live.Token == token {
		delete(b.uploads, id)
	}
	b.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

// lookupUploadTicket 校验票据编号、token 与寿命。过期票据顺手清理，
// 避免 uploads 只增不减。
func (b *Bridge) lookupUploadTicket(id, token string) (*uploadTicket, bool) {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(token) == "" {
		return nil, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.uploads[id]
	if t == nil || t.Token != token {
		return nil, false
	}
	if !t.CreatedAt.IsZero() && time.Since(t.CreatedAt) > uploadTicketTTL {
		delete(b.uploads, id)
		return nil, false
	}
	return t, true
}

// pruneUploadTicketsLocked 先清过期票据，再按最旧优先压到上限以内。
// 调用方必须持有 b.mu。
func (b *Bridge) pruneUploadTicketsLocked(now time.Time) {
	for id, t := range b.uploads {
		if t == nil || (!t.CreatedAt.IsZero() && now.Sub(t.CreatedAt) > uploadTicketTTL) {
			delete(b.uploads, id)
		}
	}
	for len(b.uploads) >= maxUploadTickets {
		oldestID := ""
		var oldest time.Time
		for id, t := range b.uploads {
			if oldestID == "" || t.CreatedAt.Before(oldest) {
				oldestID, oldest = id, t.CreatedAt
			}
		}
		if oldestID == "" {
			break
		}
		delete(b.uploads, oldestID)
	}
}

// formatUploadDuration 让毫秒级以下的耗时显示成 <1ms，避免文案里出现误导性的 0s。
func formatUploadDuration(d time.Duration) string {
	if d < time.Millisecond {
		return "<1ms"
	}
	return d.Round(time.Millisecond).String()
}

// uploadForwardOutcome 汇总一次上传转发的结果与诊断信息：Attempts/Duration 直接进
// 错误文案与日志，用来区分「上游 502」「连接被掐断」「耗时异常」。
type uploadForwardOutcome struct {
	Status   int
	Body     []byte
	Err      error
	Attempts int
	Duration time.Duration
}

// forwardUploadToUserAuth 把参考素材转发到 utoken 的对象存储。网关 502/503/504、
// 429、408 与连接超时/重置属于临时失败：短退避重试 1 次；4xx 说明素材本身或
// 会话有问题，不重试，直接透传真实状态，避免把存储失败伪装成参数错误。
func (b *Bridge) forwardUploadToUserAuth(ctx context.Context, contentType string, payload []byte) uploadForwardOutcome {
	started := time.Now()
	outcome := uploadForwardOutcome{}
	for attempt := 0; attempt < uploadForwardAttempts; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(uploadForwardBackoff * time.Duration(1<<(attempt-1)))
			select {
			case <-ctx.Done():
				timer.Stop()
				outcome.Err = ctx.Err()
				outcome.Attempts = attempt
				outcome.Duration = time.Since(started)
				return outcome
			case <-timer.C:
			}
		}
		attemptStarted := time.Now()
		resp, err := b.doUserAuthRequestWithClient(ctx, b.uploadHTTPClient(), http.MethodPost, "/pg/files/upload", contentType, payload)
		if err != nil {
			log.Printf("[yundashi] upload forward attempt %d/%d failed after %s: %v",
				attempt+1, uploadForwardAttempts, formatUploadDuration(time.Since(attemptStarted)), err)
			outcome.Err, outcome.Status, outcome.Body = err, 0, nil
			if errors.Is(err, errSessionAuthExpired) || !b.isAuthenticated() {
				outcome.Status = http.StatusUnauthorized
				outcome.Attempts = attempt + 1
				outcome.Duration = time.Since(started)
				return outcome
			}
			if ctx.Err() != nil {
				outcome.Attempts = attempt + 1
				outcome.Duration = time.Since(started)
				return outcome
			}
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		log.Printf("[yundashi] upload forward attempt %d/%d status=%d elapsed=%s",
			attempt+1, uploadForwardAttempts, resp.StatusCode, formatUploadDuration(time.Since(attemptStarted)))
		if readErr != nil {
			outcome.Err, outcome.Status, outcome.Body = readErr, resp.StatusCode, nil
			continue
		}
		if !isRetryableUploadForwardStatus(resp.StatusCode) {
			outcome.Status, outcome.Body, outcome.Err = resp.StatusCode, data, nil
			outcome.Attempts = attempt + 1
			outcome.Duration = time.Since(started)
			return outcome
		}
		outcome.Status, outcome.Body = resp.StatusCode, data
		outcome.Err = fmt.Errorf("utoken upload returned %d", resp.StatusCode)
	}
	outcome.Attempts = uploadForwardAttempts
	outcome.Duration = time.Since(started)
	return outcome
}

func isRetryableUploadForwardStatus(status int) bool {
	return status == http.StatusRequestTimeout ||
		status == http.StatusTooManyRequests ||
		status >= 500
}

func uploadStorageFailure(message string) map[string]any {
	return map[string]any{"error": map[string]any{
		"code":         "storage_put_failed",
		"category":     "upstream",
		"message":      message,
		"user_message": message,
	}}
}

// uploadIncompleteFailure 必须带 media_upload_incomplete：桌面端只对这个错误码
// 放行「补传后重试」，否则会把一次存储失败覆盖成 400 invalid_params。
func uploadIncompleteFailure(message string) map[string]any {
	return map[string]any{"error": map[string]any{
		"code":         "media_upload_incomplete",
		"category":     "upstream",
		"message":      message,
		"user_message": message,
	}}
}
