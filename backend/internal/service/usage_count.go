package service

import (
	"context"
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
)

// UsageCountRepository 将按需计数与明细读取分开，避免计数时加载记录关联。
type UsageCountRepository interface {
	CountWithFilters(context.Context, usagestats.UsageLogFilters) (int64, error)
}

func (s *UsageService) CountWithFilters(ctx context.Context, filters usagestats.UsageLogFilters) (int64, error) {
	repo, ok := s.usageRepo.(UsageCountRepository)
	if !ok {
		return 0, fmt.Errorf("使用记录计数暂不可用")
	}
	return repo.CountWithFilters(ctx, filters)
}
