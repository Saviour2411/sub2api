package service

import (
	"encoding/json"
	"math"

	"github.com/tidwall/gjson"
)

// Anthropic 的顶层 usage 已包含普通 message 轮次，但不含 compaction。
// 压缩后继续生成时 stop_reason 也可能是 end_turn，按实际用量明细判断。
func anthropicCompactionTokens(iterations gjson.Result) *UsageTokens {
	if !iterations.IsArray() {
		return nil
	}
	var total UsageTokens
	iterations.ForEach(func(_, item gjson.Result) bool {
		if item.Get("type").String() != "compaction" {
			return true
		}
		read := func(path string) int {
			n, ok := boundedJSONNonNegativeInt(item.Get(path))
			if !ok || n > math.MaxInt32 {
				return 0
			}
			return n
		}
		tokens := UsageTokens{
			InputTokens:           read("input_tokens"),
			OutputTokens:          read("output_tokens"),
			CacheReadTokens:       read("cache_read_input_tokens"),
			CacheCreationTokens:   read("cache_creation_input_tokens"),
			CacheCreation5mTokens: read("cache_creation.ephemeral_5m_input_tokens"),
			CacheCreation1hTokens: read("cache_creation.ephemeral_1h_input_tokens"),
		}
		if tokens.CacheCreationTokens == 0 {
			tokens.CacheCreationTokens = tokens.CacheCreation5mTokens + tokens.CacheCreation1hTokens
		}
		tokens.CacheCreation5mTokens, tokens.CacheCreation1hTokens = normalizeCacheCreationBreakdown(tokens)
		total.InputTokens += tokens.InputTokens
		total.OutputTokens += tokens.OutputTokens
		total.CacheReadTokens += tokens.CacheReadTokens
		total.CacheCreationTokens += tokens.CacheCreationTokens
		total.CacheCreation5mTokens += tokens.CacheCreation5mTokens
		total.CacheCreation1hTokens += tokens.CacheCreation1hTokens
		return true
	})
	if total == (UsageTokens{}) {
		return nil
	}
	return &total
}

func anthropicCompactionFromMap(usage map[string]any) *UsageTokens {
	iterations, _ := usage["iterations"].([]any)
	if len(iterations) == 0 {
		return nil
	}
	raw, err := json.Marshal(iterations)
	if err != nil {
		return nil
	}
	return anthropicCompactionTokens(gjson.ParseBytes(raw))
}

// SSE 各帧给出累计快照。先还原普通消息的计数，再合并本帧顶层字段，
// 最后只加一次压缩快照。未重发压缩明细的帧沿用上次快照。
func (u *ClaudeUsage) removeCompaction() {
	if c := u.compaction; c != nil {
		u.InputTokens -= c.InputTokens
		u.OutputTokens -= c.OutputTokens
		u.CacheReadInputTokens -= c.CacheReadTokens
		u.CacheCreationInputTokens -= c.CacheCreationTokens
		u.CacheCreation5mTokens -= c.CacheCreation5mTokens
		u.CacheCreation1hTokens -= c.CacheCreation1hTokens
	}
}

func (u *ClaudeUsage) includeCompaction(snapshot *UsageTokens) {
	if snapshot != nil {
		u.compaction = snapshot
	}
	c := u.compaction
	if c == nil {
		return
	}
	// 先按普通消息自己的 TTL 明细补齐缺失的总量，再合并压缩写入。
	if u.CacheCreationInputTokens <= 0 || u.cacheCreationInputTokensFromDetails {
		u.CacheCreationInputTokens = max(0, u.CacheCreation5mTokens) + max(0, u.CacheCreation1hTokens)
		u.cacheCreationInputTokensFromDetails = u.CacheCreationInputTokens > 0
	}
	// usage_logs 的 token 列是 PostgreSQL integer，异常快照不能导致整笔入账失败。
	if c.InputTokens > math.MaxInt32-u.InputTokens || c.OutputTokens > math.MaxInt32-u.OutputTokens ||
		c.CacheReadTokens > math.MaxInt32-u.CacheReadInputTokens || c.CacheCreationTokens > math.MaxInt32-u.CacheCreationInputTokens ||
		c.CacheCreation5mTokens > math.MaxInt32-u.CacheCreation5mTokens || c.CacheCreation1hTokens > math.MaxInt32-u.CacheCreation1hTokens {
		u.compaction = nil
		return
	}
	u.InputTokens += c.InputTokens
	u.OutputTokens += c.OutputTokens
	u.CacheReadInputTokens += c.CacheReadTokens
	u.CacheCreationInputTokens += c.CacheCreationTokens
	u.CacheCreation5mTokens += c.CacheCreation5mTokens
	u.CacheCreation1hTokens += c.CacheCreation1hTokens
}
