//go:build integration

package repository

import (
	"context"
	"encoding/json"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestBlueGreen254ResellerUpgrade(t *testing.T) {
	db, _, _ := specialMigrationFixture(t)
	_, err := db.Exec("DROP SCHEMA public CASCADE; CREATE SCHEMA public")
	require.NoError(t, err)
	batch := []blueGreenMigration{blueGreenResellerMigration}
	files := historicalBlueGreenUpgrade(t, db, batch)
	wire, err := json.Marshal(blueGreenMigrationPolicy{Version: 1, Migrations: batch})
	require.NoError(t, err)
	policy, err := parseBlueGreenMigrationPolicy(string(wire))
	require.NoError(t, err)
	apply := func() error { return applyMigrationsFSWithPolicy(context.Background(), db, files, policy) }
	_, err = db.Exec("CREATE TABLE public.reseller_collision(id int)")
	require.NoError(t, err)
	require.ErrorContains(t, apply(), "基线不符")
	_, err = db.Exec("DROP TABLE public.reseller_collision")
	require.NoError(t, err)
	require.NoError(t, apply())
	require.NoError(t, apply())
	_, err = db.Exec("INSERT INTO users(email,password_hash,role,balance) VALUES ('old254@example.invalid','test','user',20); UPDATE users SET balance=balance-5 WHERE email='old254@example.invalid'")
	require.NoError(t, err)
	_, err = db.Exec("UPDATE users SET role='reseller' WHERE email='old254@example.invalid'")
	require.ErrorContains(t, err, "sub2api_bg254_hold")
	var ok bool
	require.NoError(t, db.QueryRow("SELECT role='user' AND balance=15 FROM users WHERE email='old254@example.invalid'").Scan(&ok))
	require.True(t, ok)
	_, err = db.Exec("ALTER TABLE reseller_profiles DROP CONSTRAINT sub2api_bg254_hold")
	require.NoError(t, err)
	require.ErrorContains(t, apply(), "漂移")
	_, err = db.Exec("UPDATE users SET role='reseller' WHERE email='old254@example.invalid'")
	require.NoError(t, err)
}
