//go:build unit

package service

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// 保留上游计费算法作兼容性对照，不接入本地运行时的请求型号计费路径。
// responseModelBillingCostEpsilon 仅供保留的上游成本比较辅助函数使用。
const responseModelBillingCostEpsilon = 1e-12

// responseModelBillingDeclaration 保留上游响应模型准入辅助契约，空值表示沿用基线模型。
// 本地两条计费主干均按请求模型计费，不调用此辅助函数改价。
//
// 渠道把 billing_model_source 设为 response_model，等于把"按哪个模型计价"的一部分
// 决定权交给上游，因此准入条件必须收紧：
//   - 只在渠道显式开启该模式时生效，其余模式一律不看响应模型；
//   - 一次请求内出现过互相冲突的模型声明时不采纳（无法确定上游究竟服务了哪个模型）；
//   - 图片 / 视频 / 网页搜索 / 语音 / 搜索附加费这类按次按量计费的请求不采纳：它们按张、
//     按秒、按次定价，与本模式的 token 定价准入检查不是同一套价格表，混用会让一个只验过
//     token 价的模型名去决定媒体单价。新增按次计费形态时必须同步扩这个入参。
//
// 调用方还必须额外满足两条：模型能被价格表确定性识别（见
// hasIdentifiedResponseModelPricing / hasIdentifiedOpenAIResponsePricing），以及通过
// responseModelBillingAdoptable 的成本准入。
func responseModelBillingDeclaration(source, responseModel string, conflict, mediaBilled bool) string {
	if source != BillingModelSourceResponse || conflict || mediaBilled {
		return ""
	}
	return strings.TrimSpace(responseModel)
}

// responseModelBillingAdoptable 判定按响应模型重算出的成本能否取代基线成本。
// 三条不变式，任一不满足都必须沿用基线（即开启本模式前的既有行为）：
//
//  1. 不得更贵——上游声明永远不能抬高用户费用；epsilon 吸收两次计算之间的浮点末位误差。
//  2. 不得把一笔本应计费的请求归零。价格表里存在把 token 价显式写成 0 的条目
//     （TokenPricingAbsent 只在 input/output 价**都缺失**时才为真，显式 0 算"有价"因而
//     能通过确定性识别那道门），放任归零等于让上游自报一个免费模型名就能白嫖。
//     基线本身就是 0 时不受影响，采纳与否都不改变金额。
//  3. 不得把计费从管理员显式配置的渠道定价切到全局价格表。渠道定价查表只做精确键与
//     前缀通配、**不剥日期后缀**，而全局价格表的确定性识别**会剥** 8 位日期后缀；上游
//     普遍自报带日期的模型 ID（如 claude-opus-4-5-20251101），若允许跨源比较，渠道加价
//     会被这类自报名字静默绕过。管理员若确实想让降级目标享受折扣，为它显式配一条渠道
//     定价即可——那是一次可审计的显式授权。
func responseModelBillingAdoptable(baseline, response *CostBreakdown, baselineChannelPriced, responseChannelPriced bool) bool {
	if baseline == nil || response == nil {
		return false
	}
	if response.TotalCost > baseline.TotalCost+responseModelBillingCostEpsilon {
		return false
	}
	if response.TotalCost <= 0 && baseline.TotalCost > 0 {
		return false
	}
	return !baselineChannelPriced || responseChannelPriced
}

// logResponseModelBillingApplied 记录一次实际生效的响应模型计费切换。
// 本模式下的少收由上游声明驱动，必须留下可审计痕迹；计费基准未变时不记录，避免刷屏。
func logResponseModelBillingApplied(component string, account *Account, requestID, baselineModel, responseModel string, baselineCost, responseCost *CostBreakdown) {
	baselineModel = strings.TrimSpace(baselineModel)
	responseModel = strings.TrimSpace(responseModel)
	if strings.EqualFold(baselineModel, responseModel) {
		return
	}
	attrs := []any{
		"component", component,
		"request_id", strings.TrimSpace(requestID),
		"baseline_model", baselineModel,
		"response_model", responseModel,
	}
	if baselineCost != nil && responseCost != nil {
		attrs = append(attrs, "baseline_cost", baselineCost.TotalCost, "billed_cost", responseCost.TotalCost)
	}
	if account != nil {
		attrs = append(attrs, "platform", account.Platform, "account_id", account.ID)
	}
	slog.Info("billing.response_model_applied", attrs...)
}

// compositeAliasHasExplicitChannelPrice 判断公开别名是否具备针对该模型显式配置的渠道/分组定价
// （排除裸 "*" 全局通配卡片与无单价的纯倍率卡片，避免 "*" 卡片把别名误留作计费模型）。
// 与 lookupChannelPricingNormalized 对齐：同时支持字面名、Codex 归一化名与剥 ":tag" 名。
func compositeAliasHasExplicitChannelPrice(resolved *ResolvedPricing, model string) bool {
	if !hasExplicitChannelOrGroupRate(resolved) {
		return false
	}
	chPricing := resolved.channelPricing
	targets := make([]string, 0, 3)
	appendTarget := func(name string) {
		normalized := normalizeChannelPricingModelName(name)
		if normalized == "" {
			return
		}
		for _, existing := range targets {
			if existing == normalized {
				return
			}
		}
		targets = append(targets, normalized)
	}
	appendTarget(model)
	if codexNorm := normalizeKnownOpenAICodexModel(model); codexNorm != "" {
		appendTarget(codexNorm)
	}
	if stripped, ok := normalizePricingModelNameForLookup(model); ok {
		appendTarget(stripped)
	}
	for _, pattern := range chPricing.Models {
		p := normalizeChannelPricingModelName(pattern)
		if p == "" || p == "*" {
			continue
		}
		for _, target := range targets {
			if p == target {
				return true
			}
			if strings.HasSuffix(p, "*") && strings.HasPrefix(target, strings.TrimSuffix(p, "*")) {
				return true
			}
		}
	}
	return false
}

func TestUpstreamBillingReferenceDeclaration(t *testing.T) {
	for _, tc := range []struct {
		name, source    string
		conflict, media bool
		want            string
	}{
		{"显式响应来源", BillingModelSourceResponse, false, false, "model-a"},
		{"请求来源", BillingModelSourceRequested, false, false, ""},
		{"声明冲突", BillingModelSourceResponse, true, false, ""},
		{"媒体计费", BillingModelSourceResponse, false, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, responseModelBillingDeclaration(tc.source, " model-a ", tc.conflict, tc.media))
		})
	}
}

func TestUpstreamBillingReferenceCostGate(t *testing.T) {
	for _, tc := range []struct {
		name                                   string
		baseline, response                     *CostBreakdown
		baselineChannel, responseChannel, want bool
	}{
		{"基线缺失", nil, &CostBreakdown{TotalCost: 1}, false, false, false},
		{"响应缺失", &CostBreakdown{TotalCost: 1}, nil, false, false, false},
		{"降价", &CostBreakdown{TotalCost: 1}, &CostBreakdown{TotalCost: 0.5}, false, false, true},
		{"涨价", &CostBreakdown{TotalCost: 1}, &CostBreakdown{TotalCost: 2}, false, false, false},
		{"不可归零", &CostBreakdown{TotalCost: 1}, &CostBreakdown{}, false, false, false},
		{"原本免费", &CostBreakdown{}, &CostBreakdown{}, false, false, true},
		{"不可绕开渠道", &CostBreakdown{TotalCost: 1}, &CostBreakdown{TotalCost: 0.5}, true, false, false},
		{"渠道内降价", &CostBreakdown{TotalCost: 1}, &CostBreakdown{TotalCost: 0.5}, true, true, true},
		{"浮点容差", &CostBreakdown{TotalCost: 1}, &CostBreakdown{TotalCost: 1 + responseModelBillingCostEpsilon/2}, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, responseModelBillingAdoptable(tc.baseline, tc.response, tc.baselineChannel, tc.responseChannel))
		})
	}
}

type upstreamBillingReferenceLogBuffer struct {
	sync.Mutex
	buffer bytes.Buffer
}

func (b *upstreamBillingReferenceLogBuffer) Write(p []byte) (int, error) {
	b.Lock()
	defer b.Unlock()
	return b.buffer.Write(p)
}

func (b *upstreamBillingReferenceLogBuffer) snapshot() string {
	b.Lock()
	defer b.Unlock()
	return b.buffer.String()
}

func TestUpstreamBillingReferenceAuditLog(t *testing.T) {
	buffer := &upstreamBillingReferenceLogBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(buffer, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	baseline, response := &CostBreakdown{TotalCost: 1}, &CostBreakdown{TotalCost: 0.5}
	logResponseModelBillingApplied("reference-test", nil, "reference-unchanged", " SAME ", "same", baseline, response)
	logResponseModelBillingApplied("reference-test", &Account{ID: 91, Platform: PlatformOpenAI}, " reference-changed ", " A ", " B ", baseline, response)
	var entries []gjson.Result
	for _, line := range strings.Split(buffer.snapshot(), "\n") {
		entry := gjson.Parse(line)
		if entry.Get("component").String() == "reference-test" {
			entries = append(entries, entry)
		}
	}
	require.Len(t, entries, 1)
	require.Equal(t, "billing.response_model_applied", entries[0].Get("msg").String())
	require.Equal(t, "reference-changed", entries[0].Get("request_id").String())
	require.Equal(t, "A", entries[0].Get("baseline_model").String())
	require.Equal(t, "B", entries[0].Get("response_model").String())
	require.Equal(t, int64(91), entries[0].Get("account_id").Int())
	require.Equal(t, 1.0, entries[0].Get("baseline_cost").Float())
	require.Equal(t, 0.5, entries[0].Get("billed_cost").Float())
}
