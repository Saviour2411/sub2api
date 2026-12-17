package repository

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// 扣费命令已完成去重。直接在原事务按当前绑定插入，未绑定时只需一次部分索引查找。
// 不更新代理账户，避免不同用户的并发消费串行化。
func bookResellerUsage(ctx context.Context, tx *sql.Tx, cmd *service.UsageBillingCommand, result *service.UsageBillingApplyResult) error {
	var batch resellerBatch
	batch.append(cmd, result)
	return batch.write(ctx, tx)
}

// 与按用户合并的扣费共用一条批量写入语句，避免逐笔请求往返数据库。
type resellerBatch struct {
	args []any
	rows []string
}

func (b *resellerBatch) append(cmd *service.UsageBillingCommand, result *service.UsageBillingApplyResult) {
	v := cmd.ResellerUsage
	if v == nil {
		return
	}
	if len(b.args) == 0 {
		b.args = append(b.args, cmd.UserID)
	}
	i := len(b.args)
	b.rows = append(b.rows, fmt.Sprintf("($%d::bigint,$%d::text,$%d::bigint,$%d::numeric(10,4),$%d::numeric(20,8),$%d::text,$%d::bigint,$%d::bigint,$%d::bigint,$%d::bigint,$%d::int,$%d::int,$%d::int,$%d::boolean,$%d::numeric(20,8),$%d::boolean)",
		i+1, i+2, i+3, i+4, i+5, i+6, i+7, i+8, i+9, i+10, i+11, i+12, i+13, i+14, i+15, i+16))
	b.args = append(b.args, cmd.APIKeyID, cmd.RequestID, v.GroupID, v.BaseRate, cmd.BalanceCost, v.Model,
		cmd.InputTokens, cmd.OutputTokens, cmd.CacheReadTokens, cmd.CacheCreationTokens, v.Images, v.Videos, v.VideoSeconds,
		cmd.BillingType == service.BillingTypeSubscription, cmd.SubscriptionCost, result.BalanceOverdrafted)
}

func (b *resellerBatch) write(ctx context.Context, tx *sql.Tx) error {
	if len(b.rows) == 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, `WITH entries(key_id,rid,gid,rate,spend,model,inputs,outputs,reads,writes,images,videos,seconds,sub,quota,overdraft) AS (
        VALUES `+strings.Join(b.rows, ",")+`
    ), source AS MATERIALIZED (
        SELECT b.id,b.reseller_id,coalesce(g.name,'未分组') AS group_name,
          CASE WHEN s.enabled THEN coalesce(c.cost,g.rate_multiplier,e.rate) ELSE coalesce(c.cost,p.default_cost) END AS cost,
          (NOT s.enabled OR c.cost IS NOT NULL) AS enabled,
          CASE WHEN s.enabled AND c.cost IS NULL THEN 0 ELSE p.share END AS share,
          e.*,statement_timestamp() AS ts
        FROM reseller_bindings b JOIN reseller_profiles p ON p.reseller_id=b.reseller_id
        CROSS JOIN entries e
        CROSS JOIN reseller_pricing_state s
        LEFT JOIN groups g ON g.id=e.gid
        LEFT JOIN reseller_group_costs c ON c.reseller_id=p.reseller_id AND c.group_id=g.id
          AND (NOT s.enabled OR (g.subscription_type='standard' AND NOT e.sub))
        WHERE b.user_id=$1 AND b.ended_at IS NULL
    ), priced AS (
        SELECT *,CASE WHEN enabled AND rate>cost AND rate>0 THEN
            spend::numeric(40,24)*(rate-cost)/rate ELSE 0 END AS profit FROM source
    )
    INSERT INTO reseller_usage_ledger(reseller_id,binding_id,user_id,api_key_id,request_id,group_id,group_name,model,
        input_tokens,output_tokens,cache_read,cache_write,images,videos,video_seconds,subscription,quota,amount,
        base_rate,cost,share,profit,earning,overdraft,below_cost,booked_at,day)
    SELECT reseller_id,id,$1,key_id,rid,coalesce(gid,0),group_name,model,inputs,outputs,reads,writes,images,videos,seconds,
        sub,quota,spend,rate,cost,share,profit,profit*share/100,overdraft,enabled AND (rate<cost OR rate<=0),ts,
        (ts AT TIME ZONE 'Asia/Shanghai')::date FROM priced`, b.args...)
	return err
}
