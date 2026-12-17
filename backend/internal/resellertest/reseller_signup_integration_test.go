//go:build integration

package resellertest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestResellerSignup(t *testing.T) {
	dsn, addr := os.Getenv("RESELLER_TEST_DB"), os.Getenv("RESELLER_TEST_REDIS")
	if dsn == "" || addr == "" {
		t.Skip("需要独立 PostgreSQL 和 Redis")
	}
	ctx := context.Background()
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	require.NoError(t, repository.ApplyMigrations(ctx, db))
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	defer func() { _ = rdb.Close() }()
	cfg := &config.Config{JWT: config.JWTConfig{Secret: "signup-test", ExpireHour: 1, AccessTokenExpireMinutes: 60, RefreshTokenExpireDays: 7},
		Default: config.DefaultConfig{UserConcurrency: 2}}
	settingsRepo := repository.NewSettingRepository(client)
	settings := service.NewSettingService(settingsRepo, cfg)
	aff := service.NewAffiliateService(repository.NewAffiliateRepository(client, db), settings, nil, nil)
	auth := service.NewAuthService(client, repository.NewUserRepository(client, db), repository.NewRedeemCodeRepository(client),
		repository.NewRefreshTokenCache(rdb), cfg, settings, nil, nil, nil, nil, nil, aff, nil)
	s := service.NewResellerService(db, nil)
	for key, value := range map[string]string{
		service.SettingKeyRegistrationEnabled: "true", service.SettingKeyInvitationCodeEnabled: "false",
		service.SettingKeyEmailVerifyEnabled: "false", service.SettingKeyAffiliateEnabled: "false",
	} {
		prev, e := settingsRepo.GetValue(ctx, key)
		restored := e == nil
		defer func() {
			if restored {
				_ = settingsRepo.Set(ctx, key, prev)
			} else {
				_ = settingsRepo.Delete(ctx, key)
			}
		}()
		require.NoError(t, settingsRepo.Set(ctx, key, value))
	}
	tag := fmt.Sprint(time.Now().UnixNano())
	email := func(name string) string { return name + tag + "@example.com" }
	create := func(name, role string) int64 {
		var id int64
		require.NoError(t, db.QueryRow("INSERT INTO users(email,password_hash,role) VALUES($1,'x',$2) RETURNING id", email(name), role).Scan(&id))
		return id
	}
	agent, other, admin := create("agent", "reseller"), create("other", "reseller"), create("admin", "admin")
	code := func(uid int64) string {
		a, e := aff.EnsureUserAffiliate(ctx, uid)
		require.NoError(t, e)
		return a.AffCode
	}
	a, b := code(agent), code(other)
	self := service.ResellerAccess{ResellerID: agent, ActorID: agent}
	op := service.ResellerAccess{ResellerID: agent, ActorID: admin, Admin: true}
	overview, e := s.Report(ctx, self, "overview", service.ResellerFilter{})
	require.NoError(t, e)
	require.Contains(t, string(overview), a)
	require.NotContains(t, string(overview), b)
	register := func(name, owner, inviter string) int64 {
		_, user, e := auth.RegisterWithReferral(ctx, email(name), "Password123!", "", "", "", service.SignupReferral{AgentCode: owner, AffiliateCode: inviter})
		require.NoError(t, e)
		return user.ID
	}
	check := func(uid, owner, inviter int64) int64 {
		var rid, bid, inv int64
		require.NoError(t, db.QueryRow(`SELECT coalesce(b.reseller_id,0),coalesce(b.id,0),coalesce(a.inviter_id,0)
			FROM users u LEFT JOIN user_affiliates a ON a.user_id=u.id
			LEFT JOIN reseller_bindings b ON b.user_id=u.id AND b.ended_at IS NULL WHERE u.id=$1`, uid).Scan(&rid, &bid, &inv))
		require.Equal(t, owner, rid)
		require.Equal(t, inviter, inv)
		return bid
	}
	source := func(uid int64) string {
		data, e := s.Report(ctx, op, "members", service.ResellerFilter{UserID: uid})
		require.NoError(t, e)
		var report struct {
			Items []struct {
				Source string `json:"binding_source"`
			} `json:"items"`
		}
		require.NoError(t, json.Unmarshal(data, &report))
		require.Len(t, report.Items, 1)
		return report.Items[0].Source
	}
	// 没有分组成本，且全站关闭邀请返利，代理邀请仍生效。
	uid := register("direct", " "+strings.ToLower(a)+" ", a)
	bid := check(uid, agent, 0)
	require.Equal(t, "signup", source(uid))
	var count int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM reseller_audit_logs WHERE action='signup_bind' AND actor_id=$1
		AND reseller_id=$2 AND (payload->>'binding_id')::bigint=$3`, uid, agent, bid).Scan(&count))
	require.Equal(t, 1, count)
	require.NoError(t, settingsRepo.Set(ctx, service.SettingKeyAffiliateEnabled, "true"))
	check(register("plain", "", ""), 0, 0)
	check(register("affiliate", "", a), 0, agent)
	check(register("combined", a, a), agent, agent)
	check(register("independent", a, b), agent, other)
	check(register("nonagent", code(uid), ""), 0, 0)
	check(register("unknown", "GONE-"+tag, ""), 0, 0)
	_, err = db.Exec("UPDATE users SET status='disabled' WHERE id=$1", other)
	require.NoError(t, err)
	check(register("disabled", b, ""), 0, 0)
	_, err = db.Exec("UPDATE users SET role='user',status='active' WHERE id=$1", other)
	require.NoError(t, err)
	check(register("revoked", b, ""), 0, 0)
	_, err = db.Exec("UPDATE users SET role='reseller' WHERE id=$1", other)
	require.NoError(t, err)

	oauth := func(name, owner string) int64 {
		_, user, e := auth.LoginOrRegisterOAuthWithReferral(ctx, email(name), name, "", service.SignupReferral{AgentCode: owner}, "", "linuxdo")
		require.NoError(t, e)
		return user.ID
	}
	check(oauth("third", a), agent, 0)
	require.Equal(t, uid, oauth("direct", b))
	require.Equal(t, bid, check(uid, agent, 0))
	_, err = s.Change(ctx, op, "unbind", "unbind"+tag, service.ResellerChange{Targets: []service.ResellerTarget{{UserID: uid, BindingID: bid, Remaining: "0"}}})
	require.NoError(t, err)
	check(oauth("direct", b), 0, 0)
	_, err = s.Change(ctx, op, "bind", "manual"+tag, service.ResellerChange{Targets: []service.ResellerTarget{{UserID: uid}}})
	require.NoError(t, err)
	require.Equal(t, "manual", source(uid))

	identity := service.EmailOAuthIdentityInput{ProviderType: "google", ProviderSubject: "id" + tag, Email: email("verified"), EmailVerified: true}
	_, verified, e := auth.LoginOrRegisterVerifiedEmailOAuthWithSignupCodes(ctx, identity, "", service.SignupReferral{AgentCode: a, AffiliateCode: b}, "")
	require.NoError(t, e)
	check(verified.ID, agent, other)
	_, again, e := auth.LoginOrRegisterVerifiedEmailOAuthWithSignupCodes(ctx, identity, "", service.SignupReferral{AgentCode: b}, "")
	require.NoError(t, e)
	require.Equal(t, verified.ID, again.ID)
	check(again.ID, agent, other)

	// 补充邮箱后，代理归属和审计随第三方身份事务一起回滚。
	_, pending, e := auth.RegisterVerifiedOAuthEmailAccount(ctx, email("pending"), "Password123!", "", "github")
	require.NoError(t, e)
	for _, commit := range []bool{false, true} {
		tx, e := client.Tx(ctx)
		require.NoError(t, e)
		e = auth.FinalizeOAuthEmailAccount(dbent.NewTxContext(ctx, tx), pending, "", "github", service.SignupReferral{AgentCode: a})
		if e != nil {
			_ = tx.Rollback()
			require.NoError(t, e)
		}
		if commit {
			require.NoError(t, tx.Commit())
			check(pending.ID, agent, 0)
		} else {
			require.NoError(t, tx.Rollback())
			check(pending.ID, 0, 0)
			require.NoError(t, db.QueryRow("SELECT count(*) FROM reseller_audit_logs WHERE actor_id=$1", pending.ID).Scan(&count))
			require.Zero(t, count)
		}
	}

	// 两条不同代理链接并发提交同一邮箱，只有建号成功的一方取得归属。
	type outcome struct {
		owner int64
		user  *service.User
		err   error
	}
	results := make(chan outcome, 2)
	for rid, raw := range map[int64]string{agent: a, other: b} {
		go func() {
			_, user, e := auth.RegisterWithReferral(ctx, email("race"), "Password123!", "", "", "", service.SignupReferral{AgentCode: raw})
			results <- outcome{rid, user, e}
		}()
	}
	var winner int64
	for range 2 {
		out := <-results
		if errors.Is(out.err, service.ErrEmailExists) {
			continue
		}
		require.NoError(t, out.err)
		require.Zero(t, winner)
		winner = out.owner
		check(out.user.ID, out.owner, 0)
	}
	require.NotZero(t, winner)

	require.NoError(t, settingsRepo.Set(ctx, service.SettingKeyInvitationCodeEnabled, "true"))
	_, _, err = auth.RegisterWithReferral(ctx, email("blocked"), "Password123!", "", "", "", service.SignupReferral{AgentCode: a})
	require.ErrorIs(t, err, service.ErrInvitationCodeRequired)
	_, err = db.Exec("INSERT INTO redeem_codes(code,type,value,status) VALUES($1,'invitation',0,'unused')", tag)
	require.NoError(t, err)
	_, allowed, e := auth.RegisterWithReferral(ctx, email("allowed"), "Password123!", "", "", tag, service.SignupReferral{AgentCode: a})
	require.NoError(t, e)
	check(allowed.ID, agent, 0)
	_, _, err = auth.RegisterWithReferral(ctx, email("blocked"), "Password123!", "", "", tag, service.SignupReferral{AgentCode: b})
	require.ErrorIs(t, err, service.ErrInvitationCodeInvalid)
	require.NoError(t, db.QueryRow("SELECT count(*) FROM users WHERE email=$1", email("blocked")).Scan(&count))
	require.Zero(t, count)
}
