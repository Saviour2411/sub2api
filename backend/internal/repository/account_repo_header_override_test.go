package repository

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestBulkUpdateHeaderOverrideClearsBothFormatsOnlyWhenDisabled(t *testing.T) {
	for _, credentials := range []map[string]any{
		{"header_override_enabled": false},
		{"header_override_enabled": true, "header_override_rules": []any{}},
		{"unrelated": true},
	} {
		exec := &recordingSQLExecutor{result: rowsAffectedResult(0)}
		repo := newAccountRepositoryWithSQL(nil, exec, nil)
		_, err := repo.BulkUpdate(context.Background(), []int64{3, 4}, service.AccountBulkUpdate{Credentials: credentials})
		require.NoError(t, err)
		require.NotEmpty(t, exec.execQueries)
		query := normalizeSQLWhitespace(exec.execQueries[0])
		const remove = "- 'header_override_rules' - 'header_overrides'"
		if credentials["header_override_enabled"] == false {
			require.Contains(t, query, remove)
		} else {
			require.NotContains(t, query, remove)
		}
	}
}
