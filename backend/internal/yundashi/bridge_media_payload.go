package yundashi

import (
	"fmt"
	"math"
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

// wan3AspectRatios 是 wan3 支持的画幅，顺序与能力覆盖表（yuncanvas-catalog-v1）一致。
var wan3AspectRatios = []struct {
	label string
	value float64
}{
	{"16:9", 16.0 / 9.0},
	{"9:16", 9.0 / 16.0},
	{"1:1", 1},
	{"4:3", 4.0 / 3.0},
	{"3:4", 3.0 / 4.0},
	{"21:9", 21.0 / 9.0},
}

// wan3AspectTolerance 是相对误差上限：1792x1024（1.75）、1344x576（2.33）
// 这类非精确像素预设要能归到最接近的支持画幅，而 3:2（1.5）不该被 16:9 抢走。
const wan3AspectTolerance = 0.1

// normalizeWan3AspectRatio 把旧画布节点里存成像素尺寸的画幅
// （1024x1024 / 1792x1024 / 1024x1792 / 1360x1024 …）归一成 wan3 接受的
// 16:9 / 9:16 / 1:1 / 4:3 / 3:4 / 21:9。
// 1.0.0 的图片尺寸字段与视频画幅字段共用同一个 config.size，
// 升级后老节点会把 "1024x1024" 原样带进 aspect_ratio。
func normalizeWan3AspectRatio(ratio string) string {
	value := strings.TrimSpace(ratio)
	if value == "" || !strings.ContainsAny(value, "xX*") {
		return value
	}
	parts := strings.FieldsFunc(value, func(r rune) bool { return r == 'x' || r == 'X' || r == '*' })
	if len(parts) != 2 {
		return ""
	}
	width, widthErr := strconv.Atoi(strings.TrimSpace(parts[0]))
	height, heightErr := strconv.Atoi(strings.TrimSpace(parts[1]))
	if widthErr != nil || heightErr != nil || width <= 0 || height <= 0 {
		return ""
	}
	aspect := float64(width) / float64(height)
	best := ""
	bestDiff := wan3AspectTolerance
	for _, candidate := range wan3AspectRatios {
		diff := math.Abs(aspect-candidate.value) / candidate.value
		if diff <= bestDiff {
			best, bestDiff = candidate.label, diff
		}
	}
	if best != "" {
		return best
	}
	// wan3 不支持的中间比例（如 3:2）退回按横竖取最接近的常用档位。
	switch {
	case width == height:
		return "1:1"
	case width > height:
		return "16:9"
	default:
		return "9:16"
	}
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

// isWanVideoModel 判断 Wan 系列视频模型（如 wan3.0-video、wan2.* 等）。
func isWanVideoModel(model string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "wan")
}

// isWan3VideoModel 判断 wan3 系列：utoken 的 ali 适配器只接受
// 480P/720P/1080P 分辨率档，任何像素尺寸（含 1:1 派生出的 1024x1024）
// 都会在提交前被「wan3.0 仅支持 480P/720P/1080P 分辨率」直接 400 拒掉。
func isWan3VideoModel(model string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "wan3")
}

// isSeedanceVideoModel 判断 Seedance 系列视频模型（如 doubao-seedance-2.0）。
func isSeedanceVideoModel(model string) bool {
	return strings.Contains(strings.ToLower(strings.TrimSpace(model)), "seedance")
}

// normalizeWan3ResolutionTier 把任意写法（480p / 1080P / 1080 / 空值 /
// 1024x1024 这类像素尺寸 / 4k）归一成 utoken 校验通过的大写档位。
// 上游只认大写 "480P"/"720P"/"1080P"（见 ark_content.go 的严格比较），
// 因此这里必须返回大写。
func normalizeWan3ResolutionTier(options map[string]any) string {
	raw := mediaStringOption(options, "resolution")
	if raw == "" {
		raw = mediaStringOption(options, "vquality")
	}
	value := strings.ToLower(strings.TrimSpace(raw))
	// 4K 在 wan3 上没有对应档位：降到最高可用的 1080P，而不是把非法写法透给上游。
	if value == "4k" || strings.Contains(value, "2160") || strings.HasPrefix(value, "3840x") || strings.HasPrefix(value, "3840*") {
		return "1080P"
	}
	switch strings.TrimSuffix(value, "p") {
	case "480":
		return "480P"
	case "720":
		return "720P"
	case "1080":
		return "1080P"
	}
	// 空值、像素尺寸（1024x1024）、未知档位统一按能力配置的默认 720P 兜底。
	return "720P"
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
func buildVideoMetadata(options map[string]any, mode, resolution, seconds string, videos, audios []string, model string) map[string]any {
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
	wan3 := isWan3VideoModel(model)
	params, _ := metadata["parameters"].(map[string]any)
	if params == nil {
		params = map[string]any{}
	}
	if ratio != "" {
		metadata["ratio"] = ratio
		metadata["aspect_ratio"] = ratio
		// ali 的 wan3 只从 parameters.ratio 读取画幅。
		params["ratio"] = ratio
	}
	if wan3 && resolution != "" {
		// utoken 的 ali 适配器把 metadata 反序列化进 AliVideoRequest，
		// 分辨率档必须落在 parameters.resolution 才会被提交前校验读到；
		// 同时清掉像素尺寸，否则 normalizeWan3Input 会拿它去 sizeToResolution 报错。
		params["resolution"] = resolution
		delete(params, "size")
	}
	if len(params) > 0 {
		metadata["parameters"] = params
	}
	if seconds != "" {
		metadata["seconds"] = seconds
		if value, err := strconv.Atoi(seconds); err == nil {
			metadata["duration"] = value
		}
	}
	if size := mediaStringOption(options, "size"); size != "" && !wan3 {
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

type mediaUpstreamSpec struct {
	TargetPath   string
	Body         map[string]any
	Is4K         bool
	ExtraHeaders map[string]string
	QueryPrefix  string
}

// buildMediaUpstreamBody 返回上游路径、请求体与是否 4K 请求（兼容旧调用方）。
func buildMediaUpstreamBody(req mediaSubmitRequest) (string, map[string]any, bool) {
	spec, err := buildMediaUpstreamSpec(req)
	if err != nil {
		return "", nil, false
	}
	return spec.TargetPath, spec.Body, spec.Is4K
}

// buildMediaUpstreamSpec 按媒体类型与模型路由构造上游请求规格。
func buildMediaUpstreamSpec(req mediaSubmitRequest) (mediaUpstreamSpec, error) {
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
			if len(images) == 1 {
				body["image"] = images[0]
			} else {
				// Ark 的 image 字段本身就是数组（多图融合），参考实现见 utoken
				// service/director/image_gen.go 的 body["image"] = ReferenceImages。
				// 多图时再单独发一个 images 是无效字段：上游只读 image 的第一张，
				// 其余参考图会被静默丢掉，画面上永远只有第一张的要素。
				body["image"] = images
			}
		}
		if len(masks) > 0 {
			// 局部编辑：蒙版必须走 /v1/images/edits 的 mask 字段，
			// 混进参考图会被上游当成第二张参考图。
			body["mask"] = masks[0]
			return mediaUpstreamSpec{TargetPath: "/v1/images/edits", Body: body}, nil
		}
		// 出图形态显式收敛成 URL：不指定时上游可能回数 MB 的 base64，桥要把整段
		// 结果读进内存再转 data URL，慢链路上既拖时间又容易触发断连。
		// 只对确认支持该字段的模型注入，避免 gpt-image-* 之类把未知参数判成 400。
		if _, exists := body["response_format"]; !exists && arkImageModelAcceptsResponseFormat(req.Model) {
			body["response_format"] = "url"
		}
		return mediaUpstreamSpec{TargetPath: "/v1/images/generations", Body: body}, nil

	case "video":
		if isWanVideoModel(req.Model) {
			return buildWanUpstreamSpec(req, options)
		}
		if isSeedanceVideoModel(req.Model) {
			return buildSeedanceUpstreamSpec(req, options)
		}
		return buildLegacyVideoUpstreamSpec(req, options, body, videos, audios), nil

	default:
		return mediaUpstreamSpec{}, nil
	}
}

func parseVideoDurationInt(options map[string]any) (int, bool) {
	for _, key := range []string{"duration", "seconds"} {
		if raw := mediaStringOption(options, key); raw != "" {
			if v, err := strconv.Atoi(raw); err == nil {
				return v, true
			}
		}
	}
	return 0, false
}

func buildWanUpstreamSpec(req mediaSubmitRequest, options map[string]any) (mediaUpstreamSpec, error) {
	var frameMedia []map[string]any
	var refMedia []map[string]any
	var refImageCount, refVideoCount, refAudioCount int
	var hasNonImageInFrame bool

	for _, ref := range req.Input.References {
		link := strings.TrimSpace(ref.URL)
		if link == "" {
			continue
		}
		kind := strings.ToLower(strings.TrimSpace(ref.Kind))
		role := strings.ToLower(strings.TrimSpace(ref.Role))
		switch kind {
		case "image":
			if role == "mask" {
				continue
			}
			if role == "first_frame" || role == "last_frame" {
				frameMedia = append(frameMedia, map[string]any{
					"type": role,
					"url":  link,
				})
			} else {
				refImageCount++
				refMedia = append(refMedia, map[string]any{
					"type": "reference_image",
					"url":  link,
				})
			}
		case "video":
			if role == "first_frame" || role == "last_frame" {
				hasNonImageInFrame = true
			}
			refVideoCount++
			refMedia = append(refMedia, map[string]any{
				"type": "reference_video",
				"url":  link,
			})
		case "audio":
			if role == "first_frame" || role == "last_frame" {
				hasNonImageInFrame = true
			}
			refAudioCount++
			refMedia = append(refMedia, map[string]any{
				"type": "reference_audio",
				"url":  link,
			})
		}
	}

	if hasNonImageInFrame {
		return mediaUpstreamSpec{}, fmt.Errorf("Wan 首尾帧模式仅支持图片，不支持视频或音频")
	}
	if len(frameMedia) > 0 && len(refMedia) > 0 {
		return mediaUpstreamSpec{}, fmt.Errorf("Wan 首尾帧（first_frame/last_frame）与参考素材（reference_*）不能混用")
	}
	if refImageCount > 10 {
		return mediaUpstreamSpec{}, fmt.Errorf("Wan 参考图片最多支持 10 张")
	}
	if refVideoCount > 5 {
		return mediaUpstreamSpec{}, fmt.Errorf("Wan 参考视频最多支持 5 个")
	}
	if refAudioCount > 5 {
		return mediaUpstreamSpec{}, fmt.Errorf("Wan 参考音频最多支持 5 个")
	}

	input := map[string]any{
		"prompt": req.Input.Prompt,
	}
	if len(frameMedia) > 0 {
		input["media"] = frameMedia
	} else if len(refMedia) > 0 {
		input["media"] = refMedia
	}

	resolution := normalizeWan3ResolutionTier(options)
	ratio := mediaStringOption(options, "ratio")
	if ratio == "" {
		ratio = mediaStringOption(options, "aspect_ratio")
	}
	ratio = normalizeWan3AspectRatio(ratio)
	if ratio == "" {
		ratio = "adaptive"
	}

	params := map[string]any{
		"resolution": resolution,
		"ratio":      ratio,
	}
	if duration, ok := parseVideoDurationInt(options); ok {
		params["duration"] = duration
	}

	body := map[string]any{
		"model":      req.Model,
		"input":      input,
		"parameters": params,
	}
	return mediaUpstreamSpec{
		TargetPath: "/api/v1/services/aigc/video-generation/video-synthesis",
		Body:       body,
		Is4K:       false,
		ExtraHeaders: map[string]string{
			"X-DashScope-Async": "enable",
		},
		QueryPrefix: "/api/v1/tasks/",
	}, nil
}

func buildSeedanceUpstreamSpec(req mediaSubmitRequest, options map[string]any) (mediaUpstreamSpec, error) {
	content := make([]map[string]any, 0, len(req.Input.References)+1)
	if strings.TrimSpace(req.Input.Prompt) != "" {
		content = append(content, map[string]any{
			"type": "text",
			"text": req.Input.Prompt,
		})
	}
	hasReferenceVideo := false
	for _, ref := range req.Input.References {
		link := strings.TrimSpace(ref.URL)
		if link == "" {
			continue
		}
		kind := strings.ToLower(strings.TrimSpace(ref.Kind))
		role := strings.ToLower(strings.TrimSpace(ref.Role))
		switch kind {
		case "image":
			if role == "mask" {
				continue
			}
			imgRole := "reference_image"
			if role == "first_frame" || role == "last_frame" {
				imgRole = role
			}
			content = append(content, map[string]any{
				"type":      "image_url",
				"image_url": map[string]any{"url": link},
				"role":      imgRole,
			})
		case "video":
			hasReferenceVideo = true
			content = append(content, map[string]any{
				"type":      "video_url",
				"video_url": map[string]any{"url": link},
				"role":      "reference_video",
			})
		case "audio":
			content = append(content, map[string]any{
				"type":      "audio_url",
				"audio_url": map[string]any{"url": link},
				"role":      "reference_audio",
			})
		}
	}

	body := map[string]any{
		"model":   req.Model,
		"content": content,
	}

	resolution := normalizeVideoResolutionTier(mediaStringOption(options, "resolution"))
	if resolution != "" {
		body["resolution"] = resolution
	}
	if !hasReferenceVideo {
		ratio := mediaStringOption(options, "aspect_ratio")
		if ratio == "" {
			ratio = mediaStringOption(options, "ratio")
		}
		if ratio != "" {
			body["ratio"] = ratio
		}
	}
	if duration, ok := parseVideoDurationInt(options); ok {
		body["duration"] = duration
	}
	for _, key := range []string{"generate_audio", "service_tier", "seed", "draft", "watermark", "return_last_frame", "draft_task_id"} {
		if val, exists := options[key]; exists && val != nil {
			body[key] = val
		}
	}

	return mediaUpstreamSpec{
		TargetPath:  "/api/v3/contents/generations/tasks",
		Body:        body,
		Is4K:        resolution == "4k",
		QueryPrefix: "/api/v3/contents/generations/tasks/",
	}, nil
}

func buildLegacyVideoUpstreamSpec(req mediaSubmitRequest, options, body map[string]any, videos, audios []string) mediaUpstreamSpec {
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
			body["duration"] = value
		}
	}
	videoSize := mediaStringOption(options, "size")
	if videoSize == "" {
		if ratio := mediaStringOption(options, "aspect_ratio"); ratio != "" {
			videoSize = sizeForAspectRatio(ratio)
		}
	}
	if videoSize != "" {
		body["size"] = videoSize
	} else {
		delete(body, "size")
	}
	body["metadata"] = buildVideoMetadata(options, mode, resolution, seconds, videos, audios, req.Model)
	return mediaUpstreamSpec{
		TargetPath:  "/v1/videos",
		Body:        body,
		Is4K:        resolution == "4k",
		QueryPrefix: "/v1/videos/",
	}
}

// arkImageModelAcceptsResponseFormat 判断模型是否属于确认支持 response_format 的
// 火山 Ark 图片家族。其它渠道不能跟着注入：gpt-image-* 在 /v1/images/generations
// 上会把未知参数判成 400；gemini/vertex/ali/xai 的适配器会自己重建请求，多余字段
// 根本到不了上游，但也没有收益。
func arkImageModelAcceptsResponseFormat(model string) bool {
	id := strings.ToLower(strings.TrimSpace(model))
	if id == "" {
		return false
	}
	for _, family := range []string{"seedream", "seededit"} {
		if strings.Contains(id, family) {
			return true
		}
	}
	return false
}
