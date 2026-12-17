package service

import (
	"context"
	"strings"

	dbent "github.com/Wei-Shaw/sub2api/ent"
)

// 注册推荐信息只传给新账号创建流程。代理归属与邀请返利分别处理。
type SignupReferral struct {
	AgentCode     string
	AffiliateCode string
}

func NormalizeSignupAgent(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	if !isValidAffiliateCodeFormat(code) {
		return ""
	}
	return code
}

// 创建用户、占用注册邀请码、写入代理归属必须一起提交。无推荐或邀请码时保留原建号路径。
func (s *AuthService) createSignupUser(ctx context.Context, user *User, invitation *RedeemCode, agent string,
	create func(context.Context, *User) error, claim func(context.Context, int64, int64) error) error {
	agent = NormalizeSignupAgent(agent)
	if agent == "" && invitation == nil {
		return create(ctx, user)
	}
	if s.entClient == nil {
		if agent != "" {
			return ErrServiceUnavailable
		}
		return createAndClaim(ctx, user, invitation, create, claim)
	}
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)
	if err = createAndClaim(txCtx, user, invitation, create, claim); err != nil {
		return err
	}
	if err = bindSignupReseller(txCtx, user.ID, agent); err != nil {
		return err
	}
	return tx.Commit()
}

func createAndClaim(ctx context.Context, user *User, invitation *RedeemCode,
	create func(context.Context, *User) error, claim func(context.Context, int64, int64) error) error {
	if err := create(ctx, user); err != nil {
		return err
	}
	if invitation != nil {
		if err := claim(ctx, invitation.ID, user.ID); err != nil {
			return ErrInvitationCodeInvalid
		}
	}
	return nil
}

// 只在刚创建账号或完成第三方新建账号的事务内调用，不提供事后认领入口。
// 无效、停用、已撤销的代理码按普通注册处理。任何绑定历史都禁止自动重新归属。
func bindSignupReseller(ctx context.Context, uid int64, rawCode string) error {
	code := NormalizeSignupAgent(rawCode)
	if code == "" {
		return nil
	}
	tx := dbent.TxFromContext(ctx)
	if tx == nil || uid <= 0 {
		return ErrServiceUnavailable
	}
	client := tx.Client()
	// 先锁定代理和邀请码，再与手动绑定、转移和调价共用同一把事务锁。
	rows, err := client.QueryContext(ctx, `
		SELECT a.user_id FROM user_affiliates a
		JOIN users u ON u.id=a.user_id JOIN reseller_profiles p ON p.reseller_id=u.id
		WHERE a.aff_code=$1 AND u.role='reseller' AND u.status='active' AND u.deleted_at IS NULL
		AND u.id<>$2 FOR SHARE OF a,u`, code, uid)
	if err != nil {
		return err
	}
	var rid int64
	if rows.Next() {
		err = rows.Scan(&rid)
	}
	if closeErr := rows.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = rows.Err(); err != nil || rid == 0 {
		return err
	}
	if _, err = client.ExecContext(ctx, "SELECT pg_advisory_xact_lock(254,3)"); err != nil {
		return err
	}
	result, err := client.ExecContext(ctx, `
		WITH eligible AS (
			SELECT u.id FROM users u CROSS JOIN reseller_pricing_state s
			WHERE u.id=$1 AND u.role='user' AND u.status='active' AND u.deleted_at IS NULL AND s.enabled
			AND NOT EXISTS (SELECT 1 FROM reseller_bindings WHERE user_id=u.id)
			FOR UPDATE OF u FOR SHARE OF s
		), bound AS (
			INSERT INTO reseller_bindings(reseller_id,user_id)
			SELECT $2,id FROM eligible ON CONFLICT DO NOTHING RETURNING id,user_id,reseller_id
		)
		INSERT INTO reseller_audit_logs(reseller_id,actor_id,action,op_key,payload,result)
		SELECT reseller_id,user_id,'signup_bind','signup:'||id,
		       jsonb_build_object('user_id',user_id,'binding_id',id),jsonb_build_object('binding_id',id)
		FROM bound`, uid, rid)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	_, err = client.ExecContext(ctx, "SELECT reseller_validate_rates($1,NULL,$2)", uid, rid)
	return err
}
