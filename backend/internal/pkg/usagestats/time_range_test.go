package usagestats

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestParseUsageTimeRange(t *testing.T) {
	for _, tc := range []struct {
		name, start, end, zone, wantStart, wantEnd string
	}{
		{"旧日期包含结束当天", "2026-11-27", "2026-11-28", "Asia/Shanghai", "2026-11-26T16:00:00Z", "2026-11-28T16:00:00Z"},
		{"精确秒不扩展结束时间", "2026-11-28T10:15:20", "2026-11-28T12:30:40", "Asia/Shanghai", "2026-11-28T02:15:20Z", "2026-11-28T04:30:40Z"},
		{"单秒区间", "2026-11-28T10:15:20", "2026-11-28T10:15:21", "UTC", "2026-11-28T10:15:20Z", "2026-11-28T10:15:21Z"},
		{"浏览器省略零秒", "2026-11-28T10:15", "2026-11-28T10:16", "UTC", "2026-11-28T10:15:00Z", "2026-11-28T10:16:00Z"},
		{"显式偏移优先于本地时区", "2026-11-28T10:15:20+08:00", "2026-11-28T02:15:21.000Z", "America/New_York", "2026-11-28T02:15:20Z", "2026-11-28T02:15:21Z"},
		{"夏令时开始日保留自然日", "2026-03-08", "2026-03-08", "America/New_York", "2026-03-08T05:00:00Z", "2026-03-09T04:00:00Z"},
		{"夏令时结束日保留自然日", "2026-11-01", "2026-11-01", "America/New_York", "2026-11-01T04:00:00Z", "2026-11-02T05:00:00Z"},
		{"混合旧日期与精确上界", "2026-11-28", "2026-11-28T00:00:01", "UTC", "2026-11-28T00:00:00Z", "2026-11-28T00:00:01Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start, end, err := ParseTimeRange(tc.start, tc.end, tc.zone)
			require.NoError(t, err)
			require.Equal(t, tc.wantStart, start.UTC().Format(time.RFC3339))
			require.Equal(t, tc.wantEnd, end.UTC().Format(time.RFC3339))
		})
	}
}

func TestParseUsageTimeRangeInvalid(t *testing.T) {
	for _, tc := range []struct{ start, end, zone string }{
		{"bad", "2026-11-28", "UTC"},
		{"2026-02-30", "2026-11-28", "UTC"},
		{"2026-11-28T10:00:00", "2026-11-28T10:00:00", "UTC"},
		{"2026-11-28T10:00:00", "2026-11-28T09:59:59", "UTC"},
		{"2026-11-28T10:00:00.123Z", "2026-11-28T11:00:00Z", "UTC"},
		{"2026-03-08T02:30:00", "2026-03-08T04:00:00", "America/New_York"},
		{"2026-11-28", "2026-11-28", "Not/A_Timezone"},
	} {
		_, _, err := ParseTimeRange(tc.start, tc.end, tc.zone)
		require.Error(t, err, "%+v", tc)
	}
}

func TestParseUsageTimeRangeOptional(t *testing.T) {
	start, end, err := ParseTimeRange("", "", "UTC")
	require.NoError(t, err)
	require.Nil(t, start)
	require.Nil(t, end)
	start, end, err = ParseTimeRange("2026-11-28T01:02:03", "", "UTC")
	require.NoError(t, err)
	require.NotNil(t, start)
	require.Nil(t, end)
}
