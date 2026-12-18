package diagnostics

import (
	"strings"
	"time"

	"infinite-canvas/backend/internal/model"
	"infinite-canvas/backend/internal/yundashi"
)

type Store interface {
	TaskForUser(userID string, id string) (*model.Task, error)
	DiagnosticTasks(userID string, from time.Time, to time.Time, taskID string, projectID string) ([]model.Task, error)
	DiagnosticTaskLogs(userID string, from time.Time, to time.Time, taskID string, projectID string) ([]model.TaskLog, error)
	DiagnosticAPICallLogs(userID string, from time.Time, to time.Time, taskID string, projectID string) ([]model.ApiCallLog, error)
	CanvasProjectForUser(userID string, id string) (*model.CanvasProject, error)
}

// ModelConfigProvider exposes the local workspace provider snapshot so the
// diagnostics bundle can include a redacted model-configuration summary.
type ModelConfigProvider interface {
	ReadLocalModelConfig() ([]byte, error)
}

type Brand interface {
	NameAndSlug() (string, string)
}

type staticBrand struct {
	name string
	slug string
}

func (b staticBrand) NameAndSlug() (string, string) {
	name := strings.TrimSpace(b.name)
	if name == "" {
		name = defaultBrandName()
	}
	slug := strings.TrimSpace(b.slug)
	if slug == "" {
		slug = defaultBrandSlug()
	}
	return name, slug
}

// 上游默认品牌只作为未加载 yuncanvas-runtime.json 时的回退值。
const (
	upstreamDefaultBrandName = "BeefTV"
	upstreamDefaultBrandSlug = "beeftv"
)

// defaultBrandName / defaultBrandSlug 优先读取当前品牌契约；
// 未激活契约时退回上游默认值，保证上游单测与无契约运行行为不变。
func defaultBrandName() string {
	if name := yundashi.ProductName(); name != "" {
		return name
	}
	return upstreamDefaultBrandName
}

func defaultBrandSlug() string {
	if slug := yundashi.AppSlug(); slug != "" {
		return slug
	}
	return upstreamDefaultBrandSlug
}

// resolveBrand 计算对外使用的品牌名与 slug。
// 注入的 Brand 缺失或仍返回上游默认值（例如外观设置未配置）时，优先采用品牌契约。
func resolveBrand(brand Brand) (string, string) {
	name, slug := "", ""
	if brand != nil {
		name, slug = brand.NameAndSlug()
	}
	name, slug = strings.TrimSpace(name), strings.TrimSpace(slug)
	if contractName := yundashi.ProductName(); contractName != "" && (name == "" || name == upstreamDefaultBrandName) {
		name = contractName
	}
	if contractSlug := yundashi.AppSlug(); contractSlug != "" && (slug == "" || slug == upstreamDefaultBrandSlug) {
		slug = contractSlug
	}
	if name == "" {
		name = defaultBrandName()
	}
	if slug == "" {
		slug = defaultBrandSlug()
	}
	return name, slug
}
