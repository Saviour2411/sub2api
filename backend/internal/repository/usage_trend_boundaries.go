package repository

import (
	"context"
	"sort"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
)

// usageTrendAggregateBounds 只选完整且已结束的汇总桶，桶边界与服务端汇总时区一致。
func usageTrendAggregateBounds(start, end, now time.Time, granularity string, loc *time.Location) (time.Time, time.Time) {
	floor := func(value time.Time) time.Time {
		value = value.In(loc)
		if granularity == "day" {
			return time.Date(value.Year(), value.Month(), value.Day(), 0, 0, 0, 0, loc)
		}
		return value.Add(-time.Duration(value.Minute())*time.Minute - time.Duration(value.Second())*time.Second - time.Duration(value.Nanosecond()))
	}
	lower, upper := floor(start), floor(end)
	if lower.Before(start) {
		if granularity == "day" {
			lower = lower.AddDate(0, 0, 1)
		} else {
			lower = lower.Add(time.Hour)
		}
	}
	if closed := floor(now); upper.After(closed) {
		upper = closed
	}
	return lower, upper
}

func (r *usageLogRepository) getUsageTrendWithBoundaries(ctx context.Context, start, end time.Time, granularity string) ([]TrendDataPoint, error) {
	loc := timezone.Location()
	if granularity == "hour" {
		// 重复或缺失的本地小时无法按固定小时拆桶，切换附近保守回源明细。
		_, transition := start.Add(-24 * time.Hour).In(loc).ZoneBounds()
		if !transition.IsZero() && transition.Before(end.Add(24*time.Hour)) {
			return nil, nil
		}
	}
	lower, upper := usageTrendAggregateBounds(start, end, time.Now(), granularity, loc)
	if !upper.After(lower) {
		return nil, nil
	}
	points, err := r.getUsageTrendFromAggregates(ctx, lower, upper, granularity)
	if err != nil || len(points) == 0 {
		// 汇总不可用时仍由原始明细路径完整回源，不返回只有边界的残缺统计。
		return nil, err
	}
	for _, edge := range [][2]time.Time{{start, lower}, {upper, end}} {
		if !edge[1].After(edge[0]) {
			continue
		}
		partial, err := r.queryUsageTrendWithFilters(ctx, edge[0], edge[1], granularity, 0, 0, 0, 0, "", "", nil, nil, nil, "", nil, nil)
		if err != nil {
			return nil, err
		}
		points = append(points, partial...)
	}
	return mergeUsageTrendPoints(points), nil
}

func mergeUsageTrendPoints(points []TrendDataPoint) []TrendDataPoint {
	byDate := make(map[string]TrendDataPoint, len(points))
	for _, point := range points {
		merged := byDate[point.Date]
		merged.Date = point.Date
		merged.Requests += point.Requests
		merged.InputTokens += point.InputTokens
		merged.OutputTokens += point.OutputTokens
		merged.CacheCreationTokens += point.CacheCreationTokens
		merged.CacheReadTokens += point.CacheReadTokens
		merged.TotalTokens += point.TotalTokens
		merged.Cost += point.Cost
		merged.ActualCost += point.ActualCost
		byDate[point.Date] = merged
	}
	result := make([]TrendDataPoint, 0, len(byDate))
	for _, point := range byDate {
		result = append(result, point)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Date < result[j].Date })
	return result
}
