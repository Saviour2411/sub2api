package usagestats

import (
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
)

// ParseTimeRange 保留旧日期的整日语义；带时间的结束值是排他上界。
func ParseTimeRange(start, end, userTZ string) (*time.Time, *time.Time, error) {
	loc := timezone.Location()
	if userTZ != "" {
		var err error
		loc, err = time.LoadLocation(userTZ)
		if err != nil {
			return nil, nil, fmt.Errorf("无效的时区")
		}
	}
	parse := func(raw, name string, upper bool) (*time.Time, error) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil, nil
		}
		for _, layout := range []string{time.DateOnly, "2006-01-02T15:04:05", "2006-01-02T15:04"} {
			value, err := time.ParseInLocation(layout, raw, loc)
			// 拒绝不存在的本地时间，避免夏令时切换时静默移动查询边界。
			if err == nil && value.Format(layout) == raw {
				if upper && layout == time.DateOnly {
					value = value.AddDate(0, 0, 1)
				}
				return &value, nil
			}
		}
		if value, err := time.Parse(time.RFC3339Nano, raw); err == nil && value.Nanosecond() == 0 {
			return &value, nil
		}
		return nil, fmt.Errorf("%s 格式无效，请使用 YYYY-MM-DD、YYYY-MM-DDTHH:mm:ss 或带时区的整秒时间", name)
	}
	startTime, err := parse(start, "start_date", false)
	if err != nil {
		return nil, nil, err
	}
	endTime, err := parse(end, "end_date", true)
	if err != nil {
		return nil, nil, err
	}
	if startTime != nil && endTime != nil && !endTime.After(*startTime) {
		return nil, nil, fmt.Errorf("结束时间必须晚于开始时间")
	}
	return startTime, endTime, nil
}
