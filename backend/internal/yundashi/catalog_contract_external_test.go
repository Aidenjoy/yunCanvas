package yundashi_test

import (
	"os"
	"testing"

	"infinite-canvas/backend/internal/beeftv"
	"infinite-canvas/backend/internal/modelcatalog"
)

// 跨层契约：internal/yundashi 侧产出的 /v1/models 样本必须能被目录侧完整消费。
// 样本由 yundashi 包的 TestBridgeCatalogPayloadMatchesCrossLayerFixture 生成/校验，
// 两边共用同一份文件；任何一侧改字段名都会在这里失败，而不是等用户发现画质选项消失。
//
// 这里用外部测试包（yundashi_test）：beeftv/modelcatalog 都 import yundashi，
// 只有外部测试包才能在不产生 import cycle 的前提下验证这条链路。
const bridgeCatalogFixturePath = "testdata/models-wan3-video.json"

func TestBridgeCatalogFixtureKeepsVideoCapabilities(t *testing.T) {
	raw, err := os.ReadFile(bridgeCatalogFixturePath)
	if err != nil {
		t.Fatalf("read bridge catalog fixture: %v", err)
	}
	parsed, err := modelcatalog.ParseChannelModelCatalog(raw, "openai")
	if err != nil {
		t.Fatalf("ParseChannelModelCatalog: %v", err)
	}
	if len(parsed) != 1 {
		t.Fatalf("parsed %d models, want 1", len(parsed))
	}
	model := parsed[0]
	if model.ModelType != "video" {
		t.Fatalf("modelType = %q, want video", model.ModelType)
	}
	if len(model.VideoCapabilities) == 0 {
		t.Fatalf("videoCapabilities 在目录解析中被丢弃: %+v", model)
	}
	version := ""
	if model.VideoCapabilitiesVersion != nil {
		version = *model.VideoCapabilitiesVersion
	}
	if version == "" {
		t.Fatalf("videoCapabilitiesVersion 缺失，能力会被当成无版本声明丢弃")
	}
	video, ok := beeftv.NormalizeVersionedVideoCapability(model.VideoCapabilities, version)
	if !ok {
		t.Fatalf("视频能力无法归一化: version=%q raw=%s", version, string(model.VideoCapabilities))
	}
	if video["defaultOperation"] != "text_to_video" {
		t.Fatalf("defaultOperation = %v, want text_to_video", video["defaultOperation"])
	}
	if ops, ok := video["operations"].([]string); !ok || len(ops) != 2 {
		t.Fatalf("operations 丢失或变形: %+v", video["operations"])
	}
}
