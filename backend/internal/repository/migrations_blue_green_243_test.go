//go:build unit

package repository

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
)

func TestBlueGreen243FixedPolicy(t *testing.T) {
	entry := blueGreen243Migration
	raw, err := migrations.FS.ReadFile(entry.Filename)
	require.NoError(t, err)
	require.NoError(t, validateBlueGreenSQL(entry, string(raw)))
	require.Error(t, validateBlueGreenSQL(entry, string(raw)+"\nSELECT 1;"))
	for _, mutate := range []func(*blueGreenMigration){
		func(e *blueGreenMigration) { e.Checksum = strings.Repeat("0", 64) },
		func(e *blueGreenMigration) { e.Table = "channel_monitors" },
		func(e *blueGreenMigration) { e.Filename = "other.sql" },
		func(e *blueGreenMigration) { e.Profile = "other" },
	} {
		bad := entry
		mutate(&bad)
		require.False(t, approvedBlueGreenSpecial(bad))
	}
	for i, entries := range [][]blueGreenMigration{{entry}, {entry, entry}, {entry, blueGreen249Migration}} {
		raw, err := json.Marshal(blueGreenMigrationPolicy{Version: 1, Migrations: entries})
		require.NoError(t, err)
		_, err = parseBlueGreenMigrationPolicy(string(raw))
		if i == 0 {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
		}
	}
}
