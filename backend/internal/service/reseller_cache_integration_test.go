//go:build integration

package service

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 两个独立监听连接分别模拟蓝绿实例，专属倍率缓存不得等到 TTL 才刷新。
func TestResellerCrossInstanceRateInvalidation(t *testing.T) {
	dsn := os.Getenv("RESELLER_TEST_DB")
	if dsn == "" {
		t.Skip("需要已迁移的隔离数据库")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer db.Close()
	instances := make([]*ResellerService, 2)
	for i := range instances {
		s := NewResellerService(db, nil)
		for j := 0; j < 2; j++ {
			r := newUserGroupRateResolver(nil, nil, time.Hour, nil, "")
			r.cache.Set("1:2", 1.5, time.Hour)
			s.resolvers = append(s.resolvers, r)
		}
		s.Start(dsn)
		defer s.Stop()
		instances[i] = s
	}
	require.Eventually(t, func() bool {
		_, e := db.Exec("SELECT pg_notify('reseller_rates_changed','')")
		if e != nil {
			return false
		}
		for _, s := range instances {
			for _, r := range s.resolvers {
				if r.Resolve(context.Background(), 1, 2, 2) != 2 {
					return false
				}
			}
		}
		return true
	}, 5*time.Second, 50*time.Millisecond)
}
