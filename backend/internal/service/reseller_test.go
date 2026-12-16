package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestResellerBaseRateAndPrecision(t *testing.T) {
	log := &UsageLog{BaseGroupRate: 1.5, RateMultiplier: 2, RequestedModel: "公开名称", Model: "内部名称", ImageCount: 1}
	v := newResellerUsage(log)
	require.Equal(t, 1.5, v.BaseRate)
	require.Equal(t, "公开名称", v.Model)
	for _, input := range []string{"", "1e-9", "NaN", "1.000000001", "1000000000000"} {
		_, err := resellerNumber(input, 8, "999999999999.99999999")
		require.Error(t, err)
	}
	n, err := resellerNumber("0.00000001", 8, "999999999999.99999999")
	require.NoError(t, err)
	require.True(t, n.IsPositive())
}

func TestResellerInvalidationRetiresCachedValue(t *testing.T) {
	r := newUserGroupRateResolver(nil, nil, time.Minute, nil, "")
	r.cache.Set("1:2", 1.5, time.Minute)
	require.Equal(t, 1.5, r.Resolve(context.Background(), 1, 2, 2))
	r.invalidateRates()
	require.Equal(t, 2.0, r.Resolve(context.Background(), 1, 2, 2))
}
