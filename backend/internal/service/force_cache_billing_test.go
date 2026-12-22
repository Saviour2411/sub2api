//go:build unit

package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestIsForceCacheBilling(t *testing.T) {
	tests := []struct {
		name     string
		ctx      context.Context
		expected bool
	}{
		{
			name:     "context without force cache billing",
			ctx:      context.Background(),
			expected: false,
		},
		{
			name:     "context with force cache billing set to true",
			ctx:      context.WithValue(context.Background(), ForceCacheBillingContextKey, true),
			expected: true,
		},
		{
			name:     "context with force cache billing set to false",
			ctx:      context.WithValue(context.Background(), ForceCacheBillingContextKey, false),
			expected: false,
		},
		{
			name:     "context with wrong type value",
			ctx:      context.WithValue(context.Background(), ForceCacheBillingContextKey, "true"),
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := IsForceCacheBilling(tt.ctx)
			if result != tt.expected {
				t.Errorf("IsForceCacheBilling() = %v, want %v", result, tt.expected)
			}
		})
	}
}

func TestWithForceCacheBilling(t *testing.T) {
	ctx := context.Background()

	// 原始上下文没有标记
	if IsForceCacheBilling(ctx) {
		t.Error("original context should not have force cache billing")
	}

	// 使用 WithForceCacheBilling 后应该有标记
	newCtx := WithForceCacheBilling(ctx)
	if !IsForceCacheBilling(newCtx) {
		t.Error("new context should have force cache billing")
	}

	// 原始上下文应该不受影响
	if IsForceCacheBilling(ctx) {
		t.Error("original context should still not have force cache billing")
	}
}

func TestForceCacheBillingRetiredPreservesActualUsageAndPrice(t *testing.T) {
	for _, legacyFlag := range []bool{false, true} {
		for _, longContext := range []bool{false, true} {
			for _, cached := range []int{0, 500} {
				t.Run(fmt.Sprintf("legacy=%v/long=%v/cache=%d", legacyFlag, longContext, cached), func(t *testing.T) {
					logs := &openAIRecordUsageLogRepoStub{}
					billing := &openAIRecordUsageBillingRepoStub{}
					svc := newGatewayRecordUsageServiceWithBillingRepoForTest(logs, billing, nil, nil)
					usage := ClaudeUsage{InputTokens: 1000, OutputTokens: 100, CacheReadInputTokens: cached, CacheCreationInputTokens: 200}
					if longContext {
						usage.InputTokens = 250000
					}
					result := &ForwardResult{RequestID: "real-usage", Model: "claude-sonnet-4", Usage: usage, Duration: time.Second}
					key, user, account := &APIKey{ID: 1}, &User{ID: 2}, &Account{ID: 3}
					expected, err := svc.billingService.CalculateCost(result.Model, usage.billingUsageTokens(), 1.1)
					require.NoError(t, err)
					if longContext {
						expected, err = svc.billingService.CalculateCostWithLongContext(result.Model, usage.billingUsageTokens(), 1.1, 200000, 2)
						require.NoError(t, err)
						err = svc.RecordUsageWithLongContext(context.Background(), &RecordUsageLongContextInput{
							Result: result, APIKey: key, User: user, Account: account, ForceCacheBilling: legacyFlag,
							LongContextThreshold: 200000, LongContextMultiplier: 2,
						})
					} else {
						err = svc.RecordUsage(context.Background(), &RecordUsageInput{Result: result, APIKey: key, User: user, Account: account, ForceCacheBilling: legacyFlag})
					}
					require.NoError(t, err)
					require.Equal(t, usage, result.Usage, "废弃标记不能修改真实用量")
					require.Equal(t, 1, billing.calls)
					require.Equal(t, usage.InputTokens, billing.lastCmd.InputTokens)
					require.Equal(t, cached, billing.lastCmd.CacheReadTokens)
					require.Equal(t, 200, billing.lastCmd.CacheCreationTokens)
					require.InDelta(t, expected.ActualCost, billing.lastCmd.BalanceCost, 1e-8)
					require.InDelta(t, expected.TotalCost, logs.lastLog.TotalCost, 1e-12)
					require.Equal(t, usage.InputTokens, logs.lastLog.InputTokens)
					require.Equal(t, cached, logs.lastLog.CacheReadTokens)
				})
			}
		}
	}
}

func TestRecordUsageWithLongContextPreservesCyberBlocked(t *testing.T) {
	logs := &openAIRecordUsageLogRepoStub{}
	billing := &openAIRecordUsageBillingRepoStub{}
	svc := newGatewayRecordUsageServiceWithBillingRepoForTest(logs, billing, nil, nil)
	result := &ForwardResult{
		RequestID: "long-context-cyber",
		Model:     "claude-sonnet-4",
		Usage:     ClaudeUsage{InputTokens: 250000, OutputTokens: 1},
		Duration:  time.Second,
	}

	err := svc.RecordUsageWithLongContext(context.Background(), &RecordUsageLongContextInput{
		Result:                result,
		APIKey:                &APIKey{ID: 1},
		User:                  &User{ID: 2},
		Account:               &Account{ID: 3},
		CyberBlocked:          true,
		LongContextThreshold:  200000,
		LongContextMultiplier: 2,
	})
	require.NoError(t, err)
	require.Equal(t, RequestTypeCyberBlocked, logs.lastLog.RequestType)
}
