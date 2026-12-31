package service

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"go.uber.org/zap"
)

func isKimiRawChat(c *gin.Context, account *Account) bool {
	return account.IsKimi() && PlatformFromAPIKey(getAPIKeyFromContext(c)) == PlatformKimi
}

// 只认上游明确报告且能和总写入对齐的分档。请求中的 ttl 无法证明实际写入时长。
func applyKimiChatCacheCreation(usage *OpenAIUsage, details gjson.Result) {
	tiers := details.Get("cache_creation")
	if !tiers.IsObject() || usage.CacheCreationInputTokens <= 0 ||
		usage.CacheCreation30mInputTokens > 0 || usage.CacheCreation12hInputTokens > 0 {
		return
	}
	// 单档响应可以省略另一个零值字段。
	read := func(key string) (int, bool) {
		value := tiers.Get(key)
		if !value.Exists() {
			return 0, true
		}
		return boundedJSONNonNegativeInt(value)
	}
	short, ok5m := read("ephemeral_5m_input_tokens")
	long, ok1h := read("ephemeral_1h_input_tokens")
	total, ok := boundedJSONNonNegativeInt(details.Get("cache_write_tokens"))
	if !ok || total != usage.CacheCreationInputTokens || !ok5m || !ok1h || short > total || long != total-short {
		logger.L().Warn("kimi.chat.cache_creation_mismatch", zap.Int("cache_write_tokens", usage.CacheCreationInputTokens))
		return
	}
	usage.CacheCreation5mTokens = short
	usage.CacheCreation1hTokens = long
}

// 在模型名还原后拆帧，保留原始 choices 和完整 usage（含供应商扩展字段）。
func splitKimiChatUsage(line string) (string, string) {
	payload, ok := extractOpenAISSEDataLine(line)
	if !ok || !gjson.Valid(payload) || !gjson.Get(payload, "choices").IsArray() || gjson.Get(payload, "error").Exists() {
		return line, ""
	}
	finish, err := sjson.Delete(payload, "usage")
	if err != nil {
		return line, ""
	}
	stats, err := sjson.SetRaw(payload, "choices", "[]")
	if err != nil {
		return line, ""
	}
	return "data: " + finish, "data: " + stats
}
