//go:build unit

package repository

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
)

func TestBlueGreen258FixedPolicy(t *testing.T) {
	entry := blueGreen258Migration
	content, err := migrations.FS.ReadFile(entry.Filename)
	require.NoError(t, err)
	require.NoError(t, validateBlueGreenSQL(entry, string(content)))
	require.Error(t, validateBlueGreenSQL(entry, string(content)+"\nSELECT 1;"))
	parse := func(entries ...blueGreenMigration) error {
		t.Helper()
		raw, err := json.Marshal(blueGreenMigrationPolicy{Version: 1, Migrations: entries})
		require.NoError(t, err)
		_, err = parseBlueGreenMigrationPolicy(string(raw))
		return err
	}
	require.NoError(t, parse(entry))
	require.Error(t, parse(entry, entry))
	require.Error(t, parse(entry, blueGreen257Migration))
	for _, change := range []func(*blueGreenMigration){
		func(m *blueGreenMigration) { m.Checksum = strings.Repeat("0", 64) },
		func(m *blueGreenMigration) { m.Filename = "259_other.sql" },
		func(m *blueGreenMigration) { m.Table = "usage_logs" },
		func(m *blueGreenMigration) { m.Profile = blueGreen257Profile },
		func(m *blueGreenMigration) {
			m.Profile, m.Table, m.Column, m.DataType = "", "usage_logs", "extra", "text"
		},
	} {
		m := entry
		change(&m)
		require.Error(t, parse(m))
	}
}
