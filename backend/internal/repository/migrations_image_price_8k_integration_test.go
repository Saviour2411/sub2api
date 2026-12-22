//go:build integration

package repository

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestImagePrice8KUpgradeAndBlueGreenGuard(t *testing.T) {
	ctx := context.Background()
	db, _, _ := specialMigrationFixture(t)
	_, err := db.Exec("DROP SCHEMA public CASCADE; CREATE SCHEMA public")
	require.NoError(t, err)
	const filename = "257_group_image_price_8k.sql"
	target := historicalBlueGreenUpgrade(t, db, []blueGreenMigration{{Filename: filename}})
	var id int64
	require.NoError(t, db.QueryRow("INSERT INTO groups(name,image_price_4k) VALUES('before-8k',0.21) RETURNING id").Scan(&id))

	// 没有专项批准时，蓝绿启动必须在改表和登记迁移之前失败。
	err = applyMigrationsFSWithPolicy(ctx, db, target, &blueGreenMigrationPolicy{Version: 1, Migrations: []blueGreenMigration{}})
	require.ErrorContains(t, err, "蓝绿待执行迁移未获批准："+filename)
	var unchanged bool
	require.NoError(t, db.QueryRow(`SELECT NOT EXISTS (SELECT 1 FROM schema_migrations WHERE filename=$1)
		AND NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name='groups' AND column_name='image_price_8k')`, filename).Scan(&unchanged))
	require.True(t, unchanged)

	// 仅在隔离库模拟普通升级和重复启动，验证旧价保留、新价可空及列注释。
	require.NoError(t, applyMigrationsFS(ctx, db, target))
	require.NoError(t, applyMigrationsFS(ctx, db, target))
	var valid bool
	require.NoError(t, db.QueryRow(`SELECT image_price_4k=0.21 AND image_price_8k IS NULL AND EXISTS (
		SELECT 1 FROM pg_attribute WHERE attrelid='groups'::regclass AND attname='image_price_8k'
		AND NOT attnotnull AND format_type(atttypid,atttypmod)='numeric(20,8)'
		AND col_description(attrelid,attnum) LIKE '8K%') FROM groups WHERE id=$1`, id).Scan(&valid))
	require.True(t, valid)
}

func (s *GroupRepoSuite) TestImagePrice8KRoundTrip() {
	price := 0.3402
	group := &service.Group{Name: "price-8k", Platform: service.PlatformGemini, RateMultiplier: 1,
		Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, ImagePrice8K: &price}
	s.Require().NoError(s.repo.Create(s.ctx, group))
	got, err := s.repo.GetByID(s.ctx, group.ID)
	s.Require().NoError(err)
	s.Require().Equal(&price, got.ImagePrice8K)
	got.ImagePrice8K = nil
	s.Require().NoError(s.repo.Update(s.ctx, got))
	got, err = s.repo.GetByID(s.ctx, group.ID)
	s.Require().NoError(err)
	s.Require().Nil(got.ImagePrice8K)
}
