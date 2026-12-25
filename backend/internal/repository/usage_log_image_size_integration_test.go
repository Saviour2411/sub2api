//go:build integration

package repository

import (
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestUsageLogImageBillingSizeConstraint(t *testing.T) {
	db, _, _ := specialMigrationFixture(t)
	_, err := db.Exec("DROP SCHEMA public CASCADE; CREATE SCHEMA public")
	require.NoError(t, err)
	files := historicalBlueGreenUpgrade(t, db, []blueGreenMigration{{Filename: "258_allow_8k_usage_log_image_size.sql"}})
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	user := mustCreateUser(t, client, &service.User{})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID})
	account := mustCreateAccount(t, client, &service.Account{Name: "image-size"})
	insert := func(images int, size any, mode string, videos int) error {
		_, err := db.Exec(`INSERT INTO usage_logs
			(user_id, api_key_id, account_id, model, image_count, image_size, billing_mode, video_count)
			VALUES ($1, $2, $3, 'test', $4, $5, $6, $7)`, user.ID, key.ID, account.ID, images, size, mode, videos)
		return err
	}
	rejected := func(size any) {
		t.Helper()
		var pgErr *pq.Error
		require.ErrorAs(t, insert(1, size, "image", 0), &pgErr)
		require.Equal(t, "usage_logs_image_billing_size_check", pgErr.Constraint)
	}
	rejected("8K")
	require.NoError(t, insert(1, "4K", "image", 0))
	require.NoError(t, applyMigrationsFS(t.Context(), db, files))
	require.NoError(t, applyMigrationsFS(t.Context(), db, files))

	// 用实际批量写入路径验证 8K 日志可以保存并原样读回。
	repo := newUsageLogRepositoryWithSQL(client, db)
	size, mode := "8K", "image"
	log := &service.UsageLog{
		UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID, RequestID: "image-8k",
		Model: "gemini-nano-banana-3", ImageCount: 1, ImageSize: &size, BillingMode: &mode,
	}
	require.NoError(t, repo.CreateBestEffort(t.Context(), log))
	defer close(repo.bestEffortBatchCh)
	var stored string
	require.NoError(t, db.QueryRow("SELECT string_agg(image_size, ',' ORDER BY id) FROM usage_logs").Scan(&stored))
	require.Equal(t, "4K,8K", stored)

	for _, tier := range []string{"1K", "2K", "4K", "mixed"} {
		require.NoError(t, insert(1, tier, "image", 0))
	}
	require.NoError(t, insert(0, nil, "token", 0))
	require.NoError(t, insert(1, nil, "video", 0))
	require.NoError(t, insert(1, nil, "token", 1))
	for _, invalid := range []any{nil, "8k", "16K"} {
		rejected(invalid)
	}
}
