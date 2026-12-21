package skills

import (
	"context"

	"infinite-canvas/backend/internal/kernel"
	"infinite-canvas/backend/internal/skillhub"
)

func (s *Service) MarketSearch(ctx context.Context, query string, page, pageSize int) (*skillhub.SearchResult, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	builtins := s.matchingBuiltinMarketReleases(query)
	client, err := marketClient()
	if err != nil {
		return nil, err
	}
	fetchPage, fetchSize := page, pageSize
	if len(builtins) > 0 {
		fetchPage = 1
		if needed := page * pageSize; needed > fetchSize {
			fetchSize = needed
		}
		if fetchSize > 100 {
			fetchSize = 100
		}
	}
	result, err := client.Search(ctx, query, "beeftv", []string{"beeftv.canvas"}, fetchPage, fetchSize)
	if len(builtins) == 0 {
		return result, err
	}
	builtinBySkillID := make(map[string]bool, len(builtins))
	builtinItems := make([]skillhub.SearchItem, 0, len(builtins))
	for _, rel := range builtins {
		builtinBySkillID[rel.SkillID] = true
		builtinItems = append(builtinItems, builtinReleaseToSearchItem(rel))
	}
	if err != nil {
		start := (page - 1) * pageSize
		if start >= len(builtinItems) {
			return nil, err
		}
		end := start + pageSize
		if end > len(builtinItems) {
			end = len(builtinItems)
		}
		return &skillhub.SearchResult{Items: builtinItems[start:end], Total: len(builtinItems), Page: page, PageSize: pageSize, Target: "beeftv"}, nil
	}
	filteredRemote := make([]skillhub.SearchItem, 0, len(result.Items))
	removedCount := 0
	for _, item := range result.Items {
		if builtinBySkillID[item.SkillID] {
			removedCount++
			continue
		}
		filteredRemote = append(filteredRemote, item)
	}
	combined := make([]skillhub.SearchItem, 0, len(builtinItems)+len(filteredRemote))
	combined = append(combined, builtinItems...)
	combined = append(combined, filteredRemote...)
	start := (page - 1) * pageSize
	if start > len(combined) {
		start = len(combined)
	}
	end := start + pageSize
	if end > len(combined) {
		end = len(combined)
	}
	result.Items = combined[start:end]
	result.Page = page
	result.PageSize = pageSize
	result.Total = result.Total - removedCount + len(builtinItems)
	return result, nil
}

func (s *Service) MarketFile(ctx context.Context, id, release, name string, offset, limit int) (*skillhub.FileChunk, error) {
	if rel, ver, ok := s.findBuiltinMarketRelease(id, release); ok {
		return s.readBuiltinMarketFile(rel, ver, name, offset, limit)
	}
	client, err := marketClient()
	if err != nil {
		return nil, err
	}
	return client.File(ctx, id, release, name, offset, limit)
}

func checkMarketRequirements(requirements []string) error {
	for _, required := range requirements {
		if required != "beeftv.canvas" && required != "model.image" && required != "model.video" && required != "model.audio" {
			return kernel.BadAuthRequest("当前工作区尚未验证技能要求的能力：" + required)
		}
	}
	return nil
}
