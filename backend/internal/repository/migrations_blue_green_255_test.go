//go:build unit

package repository

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
)

func TestBlueGreen255Policy(t *testing.T) {
	raw, err := migrations.FS.ReadFile(blueGreen255Migration.Filename)
	require.NoError(t, err)
	require.NoError(t, validateBlueGreenSQL(blueGreen255Migration, string(raw)))
	require.Error(t, validateBlueGreenSQL(blueGreen255Migration, string(raw)+"\n-- 未批准的改动"))
	wire, err := json.Marshal(blueGreenMigrationPolicy{Version: 1, Migrations: []blueGreenMigration{blueGreen255Migration}})
	require.NoError(t, err)
	_, err = parseBlueGreenMigrationPolicy(string(wire))
	require.NoError(t, err)
	wire, err = json.Marshal(blueGreenMigrationPolicy{Version: 1, Migrations: []blueGreenMigration{blueGreen255Migration, blueGreenResellerMigration}})
	require.NoError(t, err)
	_, err = parseBlueGreenMigrationPolicy(string(wire))
	require.Error(t, err)
}
