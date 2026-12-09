package yundashi

import (
	"strconv"
	"strings"
)

// ---------------------------------------------------------------------------
// 请求体构造：全媒体参数、角色与画幅
// ---------------------------------------------------------------------------

type mediaSubmitReference struct {
	Kind string `json:"kind"`
	Role string `json:"role"`
	URL  string `json:"url"`
}

type mediaSubmitRequest struct {
	TaskRef   string `json:"task_ref"`
	MediaType string `json:"media_type"`
	Model     string `json:"model"`
	Operation string `json:"operation"`
	Input     struct {
		Prompt     string                 `json:"prompt"`
		References []mediaSubmitReference `json:"references"`
	} `json:"input"`
	Options map[string]any `json:"options"`
}

func splitMediaReferences(refs []mediaSubmitReference) (masks, images, videos, audios []string) {
	for _, ref := range refs {
		link := strings.TrimSpace(ref.URL)
		if link == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(ref.Kind)) {
		case "image":
			if strings.EqualFold(strings.TrimSpace(ref.Role), "mask") {
				masks = append(masks, link)
				continue
			}
			images = append(images, link)
		case "video":
			videos = append(videos, link)
		case "audio":
			audios = append(audios, link)
		}
	}
	return masks, images, videos, audios
}

// orderVideoFrameImages 按 utoken 适配器要求的顺序给出参考图，并给出 metadata.mode。
// 火山方舟（doubao/arknative）只认 mode + 图片顺序决定 first_frame / last_frame，
// 顺序错了首尾帧就会静默降级成普通参考图。
func orderVideoFrameImages(refs []mediaSubmitReference) ([]string, string) {
	var first, last string
	rest := make([]string, 0, len(refs))
	for _, ref := range refs {
		if !strings.EqualFold(strings.TrimSpace(ref.Kind), "image") {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(ref.Role), "mask") {
			continue
		}
		link := strings.TrimSpace(ref.URL)
		if link == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(ref.Role)) {
		case "first_frame":
			if first == "" {
				first = link
			} else {
				rest = append(rest, link)
			}
		case "last_frame":
			if last == "" {
				last = link
			} else {
				rest = append(rest, link)
			}
		default:
			rest = append(rest, link)
		}
	}
	switch {
	case first != "" && last != "":
		return append([]string{first, last}, rest...), "first_last_frame"
	case first != "":
		return append([]string{first}, rest...), "first_frame"
	case last != "":
		// 只有尾帧时不能冒充首帧，保持参考图语义交给上游判断。
		return append([]string{last}, rest...), ""
	}
	return rest, ""
}

// normalizeVideoResolutionTier 与 utoken 的 4K 口径对齐：只有 "4k" 才触发 4K Key，
// 同时把 2160/3840x2160 这类等价写法归一成 "4k"，避免桥接层与 utoken 判定不一致
// 而被「当前密钥仅允许 4K 视频请求」拒掉。
func normalizeVideoResolutionTier(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" {
		return ""
	}
	if value == "4k" || strings.Contains(value, "2160") || strings.HasPrefix(value, "3840x") || strings.HasPrefix(value, "3840*") {
		return "4k"
	}
	return value
}

// sizeForAspectRatio 只在 kling 这类按 size 反推画幅的渠道上补齐尺寸；
// 不认识的画幅返回空，交给上游默认值，避免硬塞成 1:1。
func sizeForAspectRatio(ratio string) string {
	switch strings.TrimSpace(ratio) {
	case "1:1":
		return "1024x1024"
	case "16:9":
		return "1280x720"
	case "9:16":
		return "720x1280"
	}
	return ""
}

func mediaStringOption(options map[string]any, key string) string {
	if raw, ok := options[key]; ok {
		if value, ok := normalizeDecimalString(raw); ok {
			return value
		}
		if value, ok := raw.(string); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// buildVideoMetadata 把用户选项同时写进 metadata：utoken 的选路/计费读顶层，
// 而真正发给上游的请求体只从 metadata 取（见 doubao convertToRequestPayload）。
func buildVideoMetadata(options map[string]any, mode, resolution, seconds string, videos, audios []string) map[string]any {
	metadata := make(map[string]any, len(options)+8)
	for key, value := range options {
		metadata[key] = value
	}
	if mode != "" {
		metadata["mode"] = mode
	}
	if resolution != "" {
		metadata["resolution"] = resolution
	}
	ratio := mediaStringOption(options, "aspect_ratio")
	if ratio == "" {
		ratio = mediaStringOption(options, "ratio")
	}
	if ratio != "" {
		metadata["ratio"] = ratio
		metadata["aspect_ratio"] = ratio
		// ali 的 wan3 只从 parameters.ratio 读取画幅。
		if _, exists := metadata["parameters"]; !exists {
			metadata["parameters"] = map[string]any{"ratio": ratio}
		}
	}
	if seconds != "" {
		metadata["seconds"] = seconds
		if value, err := strconv.Atoi(seconds); err == nil {
			metadata["duration"] = value
		}
	}
	if size := mediaStringOption(options, "size"); size != "" {
		metadata["size"] = size
	}
	if len(videos) > 0 {
		metadata["video_urls"] = videos
	}
	if len(audios) > 0 {
		metadata["audio_urls"] = audios
	}
	return metadata
}

// buildMediaUpstreamBody 返回上游路径、请求体与是否 4K 请求。
func buildMediaUpstreamBody(req mediaSubmitRequest) (string, map[string]any, bool) {
	options := make(map[string]any, len(req.Options))
	for key, value := range req.Options {
		options[key] = value
	}
	body := map[string]any{
		"model":  req.Model,
		"prompt": req.Input.Prompt,
	}
	for key, value := range options {
		body[key] = value
	}

	masks, images, videos, audios := splitMediaReferences(req.Input.References)

	switch strings.ToLower(strings.TrimSpace(req.MediaType)) {
	case "image":
		if len(images) > 0 {
			body["image"] = images[0]
			if len(images) > 1 {
				body["images"] = images
			}
		}
		if len(masks) > 0 {
			// 局部编辑：蒙版必须走 /v1/images/edits 的 mask 字段，
			// 混进参考图会被上游当成第二张参考图。
			body["mask"] = masks[0]
			return "/v1/images/edits", body, false
		}
		return "/v1/images/generations", body, false

	case "video":
		orderedImages, mode := orderVideoFrameImages(req.Input.References)
		if len(orderedImages) > 0 {
			body["image"] = orderedImages[0]
			body["images"] = orderedImages
		}
		resolution := normalizeVideoResolutionTier(mediaStringOption(options, "resolution"))
		if resolution != "" {
			body["resolution"] = resolution
		}
		seconds := ""
		if raw, ok := options["seconds"]; ok {
			if normalized, converted := normalizeDecimalString(raw); converted {
				seconds = normalized
				body["seconds"] = normalized
			}
		}
		if seconds != "" {
			if value, err := strconv.Atoi(seconds); err == nil {
				// doubao 读 seconds，kling/vidu/hailuo/jimeng/ali 读 duration，
				// 少写一个就会静默退回默认 5 秒。
				body["duration"] = value
			}
		}
		if size := mediaStringOption(options, "size"); size != "" {
			body["size"] = size
		} else if ratio := mediaStringOption(options, "aspect_ratio"); ratio != "" {
			if derived := sizeForAspectRatio(ratio); derived != "" {
				body["size"] = derived
			}
		}
		body["metadata"] = buildVideoMetadata(options, mode, resolution, seconds, videos, audios)
		return "/v1/videos", body, resolution == "4k"

	default:
		return "", nil, false
	}
}
