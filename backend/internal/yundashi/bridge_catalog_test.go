package yundashi

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInferBridgeCapabilityCoversOnlineModels(t *testing.T) {
	cases := []struct {
		id      string
		rawType string
		want    string
	}{
		// 上游 type 为空时全靠名称兜底，这几条是线上主力模型。
		{"hailuo-02", "", "video"},
		{"hailuo-2.3-fast", "", "video"},
		{"wan3.0-video", "", "video"},
		{"wan2.2-t2v-plus", "", "video"},
		{"doubao-seedance-2.0", "", "video"},
		{"doubao-seedance-2.0-pro", "", "video"},
		{"minimax-h3-max", "", "video"},
		{"kling-video-v3", "", "video"},
		{"doubao-seedream-5-0", "", "image"},
		{"hy-image-v3", "", "image"},
		{"midjourney-v8.2", "", "image"},
		// wanx 是图片系列，不能被 wan 前缀误判成视频。
		{"wanx-v1", "", "image"},
		{"gpt-image-1", "", "image"},
		// 音频/转写不能被 image/video 词汇误伤。
		{"gpt-4o-audio-preview", "", "audio"},
		{"doubao-tts-2.0", "", "audio"},
		{"whisper-1", "", "audio"},
		// 显式 type 优先于名称。
		{"doubao-seedance-2.0", "image", "image"},
		{"some-chat-model", "", "text"},
		{"claude-sonnet-4-5", "", "text"},
		{"", "", "text"},
	}
	for _, tc := range cases {
		if got := inferBridgeCapability(tc.id, tc.rawType); got != tc.want {
			t.Errorf("inferBridgeCapability(%q, %q) = %q, want %q", tc.id, tc.rawType, got, tc.want)
		}
	}
}

func TestBuildBridgeCatalogItemNormalizesModelType(t *testing.T) {
	item := buildBridgeCatalogItem(bridgeCatalogModel{
		ID:      "hailuo-02",
		Object:  "model",
		OwnedBy: "utoken",
	}, nil, nil)

	for _, key := range []string{"modelType", "model_type", "capability"} {
		if got := item[key]; got != "video" {
			t.Fatalf("%s = %v, want video（归一化结果必须写进 camelCase，前端只读 modelType）", key, got)
		}
	}
	endpoints, ok := item["supportedEndpointTypes"].([]string)
	if !ok || len(endpoints) != 1 || endpoints[0] != "openai-video" {
		t.Fatalf("supportedEndpointTypes = %v, want [openai-video]", item["supportedEndpointTypes"])
	}
	if _, ok := item["upstreamType"]; ok {
		t.Fatalf("上游 type 为空时不应写 upstreamType: %v", item["upstreamType"])
	}

	withType := buildBridgeCatalogItem(bridgeCatalogModel{ID: "m1", RawType: "text"}, nil, nil)
	if withType["modelType"] != "text" || withType["upstreamType"] != "text" {
		t.Fatalf("显式 type 应同时写入 modelType 与 upstreamType，got %v / %v", withType["modelType"], withType["upstreamType"])
	}
}

func TestBuildBridgeCatalogItemAppliesCapabilityOverrides(t *testing.T) {
	overrides := map[string]map[string]any{
		"doubao-seedance-2.0*": {
			"videoCapabilitiesVersion": "yuncanvas-catalog-v1",
			"videoCapabilities":        map[string]any{"resolutions": []string{"720p"}},
		},
		"exact-model": {
			"displayName": "精确覆盖",
		},
	}

	wildcard := buildBridgeCatalogItem(bridgeCatalogModel{ID: "doubao-seedance-2.0-pro"}, nil, overrides)
	if wildcard["videoCapabilitiesVersion"] != "yuncanvas-catalog-v1" {
		t.Fatalf("前缀覆盖未生效: %v", wildcard)
	}
	if wildcard["video_capabilities_version"] != "yuncanvas-catalog-v1" {
		t.Fatalf("覆盖表必须同时给出 snake_case 别名（前端直连目录只读 snake）: %v", wildcard)
	}
	if wildcard["video_capabilities"] == nil {
		t.Fatalf("video_capabilities 别名缺失: %v", wildcard)
	}
	if wildcard["modelType"] != "video" {
		t.Fatalf("覆盖表不应改写归一化能力，got %v", wildcard["modelType"])
	}

	exact := buildBridgeCatalogItem(bridgeCatalogModel{ID: "exact-model"}, nil, overrides)
	if exact["displayName"] != "精确覆盖" {
		t.Fatalf("精确覆盖未生效: %v", exact["displayName"])
	}

	// 最长前缀优先，短前缀不能抢走更长规则的覆盖。
	longest := capabilityOverrideFor("doubao-seedance-2.0-pro", map[string]map[string]any{
		"doubao-*":             {"displayName": "短"},
		"doubao-seedance-2.0*": {"displayName": "长"},
	})
	if longest["displayName"] != "长" {
		t.Fatalf("最长前缀规则未生效: %v", longest["displayName"])
	}

	if capabilityOverrideFor("hailuo-02", overrides) != nil {
		t.Fatal("不匹配的模型不应拿到覆盖项")
	}
}

func TestCapabilityOverrideCandidatesPrefersExecutableDir(t *testing.T) {
	exeDir := t.TempDir()
	repoDir := t.TempDir()
	exePath := filepath.Join(exeDir, capabilityOverrideFileName)
	repoPath := filepath.Join(repoDir, capabilityOverrideFileName)

	if err := os.WriteFile(exePath, []byte(`{"from-exe":{"displayName":"exe"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(repoPath, []byte(`{"from-repo":{"displayName":"repo"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// exeDir 优先：即使仓库兜底也在候选里，也只读 exeDir 那份。
	got := loadCapabilityOverridesFrom([]string{exePath, repoPath})
	if _, ok := got["from-exe"]; !ok {
		t.Fatalf("未优先加载 exeDir 覆盖表: %v", got)
	}

	// exeDir 那份是坏 JSON 时必须继续往下找仓库兜底，不能整体失效。
	if err := os.WriteFile(exePath, []byte(`{not-json`), 0o600); err != nil {
		t.Fatal(err)
	}
	got = loadCapabilityOverridesFrom([]string{exePath, repoPath})
	if _, ok := got["from-repo"]; !ok {
		t.Fatalf("exeDir 坏 JSON 时未回退仓库兜底: %v", got)
	}

	if loadCapabilityOverridesFrom([]string{filepath.Join(exeDir, "missing.json")}) != nil {
		t.Fatal("没有任何可读候选时应返回 nil")
	}
}

func TestCapabilityOverrideCandidatesLayout(t *testing.T) {
	paths := capabilityOverrideCandidates()
	if len(paths) == 0 {
		t.Fatal("候选路径为空")
	}
	last := paths[len(paths)-1]
	if last != filepath.Join("yuncanvas-shell", "catalog", capabilityOverrideFileName) {
		t.Fatalf("仓库兜底必须是最后一项，got %q", last)
	}
	for _, p := range paths[:len(paths)-1] {
		if filepath.Base(p) != capabilityOverrideFileName {
			t.Fatalf("候选路径文件名不对: %q", p)
		}
	}
}
