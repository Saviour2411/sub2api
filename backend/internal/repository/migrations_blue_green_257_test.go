//go:build unit

package repository

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
)

func TestBlueGreen257FixedPolicy(t *testing.T) {
	entry := blueGreen257Migration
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
	require.Error(t, parse(entry, blueGreen248Migration))
	require.Error(t, parse(entry, blueGreenMigration{Filename: "258_extra.sql", Table: "groups",
		Column: "extra", DataType: "text", Checksum: strings.Repeat("0", 64)}))
	for _, change := range []func(*blueGreenMigration){
		func(m *blueGreenMigration) { m.Checksum = strings.Repeat("0", 64) },
		func(m *blueGreenMigration) { m.Filename = "258_other.sql" },
		func(m *blueGreenMigration) { m.Table = "groups" },
		func(m *blueGreenMigration) { m.Profile = blueGreen248Profile },
		func(m *blueGreenMigration) {
			m.Profile, m.Table, m.Column, m.DataType = "", "groups", "image_price_8k", "text"
		},
	} {
		m := entry
		change(&m)
		require.Error(t, parse(m))
	}
}
