package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestModelQualitySameModelConfig(t *testing.T) {
	s, repo, keys, _, _ := qualityFixture()
	delete(keys.keys, 6)
	ctx := context.Background()
	c, err := s.ConfigV2(ctx)
	require.NoError(t, err)
	require.Nil(t, c.Questions[1].Rule.Judge)
	_, reason := s.qualityV2Readiness(ctx, c, c.Groups[0])
	require.Empty(t, reason)
	c.Groups[0].Targets[0].MaxOutputTokens = 0
	c.Groups[0].Targets[0].TimeoutSeconds = 0
	c.Questions[1].Rule.Judge = &ModelQualityCall{Protocol: "obsolete", GroupID: 999}
	require.NoError(t, s.SaveConfigV2(ctx, 3, c))
	require.Nil(t, repo.config.Questions[1].Rule.Judge)
	require.Equal(t, 128000, repo.config.Groups[0].Targets[0].MaxOutputTokens)
	require.Equal(t, 1200, repo.config.Groups[0].Targets[0].TimeoutSeconds)
	c.Groups[0].Targets[0].MaxOutputTokens = 4096
	c.Groups[0].Targets[0].TimeoutSeconds = 90
	require.NoError(t, s.SaveConfigV2(ctx, 3, c))
	require.Equal(t, 4096, repo.config.Groups[0].Targets[0].MaxOutputTokens)
	require.Equal(t, 90, repo.config.Groups[0].Targets[0].TimeoutSeconds)
}

func TestModelQualitySameModelJudgment(t *testing.T) {
	_, repo, _, runner, client := qualityFixture()
	task := qualityFixtureTask(repo, 1)
	call := task.Specification.Target.ModelQualityCall
	task.Specification.Question.Rule.Judge = &call
	client.outputs = []string{"<svg>作品</svg>", "通过"}
	runner.execute(repo, task)
	require.Equal(t, "ready_judge", task.Status)
	task.Status = "judging"
	task.Result.Judgment.Attempts = 1
	runner.execute(repo, task)
	require.Equal(t, "normal", task.Result.Verdict)
	require.Len(t, client.calls, 2)
	require.Equal(t, client.calls[0], client.calls[1])
	require.NotEqual(t, client.prompts[0], client.prompts[1])
}

func TestModelQualitySharedJudgeConfig(t *testing.T) {
	s, repo, keys, runner, client := qualityFixture()
	ctx := context.Background()
	c, err := s.ConfigV2(ctx)
	require.NoError(t, err)
	id := int64(6)
	c.DefaultJudge = &ModelQualityCall{
		GroupID: 8, KeyID: &id, OwnerID: 99, Model: "  shared  ", Protocol: "messages",
		ReasoningEffort: "high", MaxOutputTokens: 2048, TimeoutSeconds: 90,
		ExtraBody: map[string]json.RawMessage{"temperature": json.RawMessage("0.1")},
	}
	require.NoError(t, s.SaveConfigV2(ctx, 3, c))
	c, err = s.ConfigV2(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 3, c.DefaultJudge.OwnerID)
	require.Equal(t, "shared", c.DefaultJudge.Model)
	target := c.Groups[0].Targets[0]
	require.Nil(t, c.JudgeFor(c.Questions[0], &target.ModelQualityCall))
	require.Equal(t, c.DefaultJudge, c.JudgeFor(c.Questions[1], &target.ModelQualityCall))
	task := qualityFixtureTask(repo, 1)
	task.Specification.Question.Rule.Judge = c.JudgeFor(c.Questions[1], &target.ModelQualityCall)
	client.outputs = []string{"<svg>作品</svg>", "通过"}
	runner.execute(repo, task)
	require.Equal(t, "ready_judge", task.Status)
	task.Status = "judging"
	task.Result.Judgment.Attempts = 1
	runner.execute(repo, task)
	require.Equal(t, "normal", task.Result.Verdict)
	require.Equal(t, []ModelQualityCall{target.ModelQualityCall, *c.DefaultJudge}, client.calls)

	// 默认密钥失效时，独立配置的题目和本地比较题仍可使用。
	delete(keys.keys, 6)
	_, reason := s.qualityV2Readiness(ctx, c, c.Groups[0])
	require.Contains(t, reason, "判题")
	group := c.Groups[0]
	group.Targets = []ModelQualityTarget{target}
	group.Targets[0].QuestionIDs = []string{c.Questions[0].ID}
	_, reason = s.qualityV2Readiness(ctx, c, group)
	require.Empty(t, reason)
	override := target.ModelQualityCall
	override.Model = "art-only"
	c.Questions[1].JudgeOverride = &override
	_, reason = s.qualityV2Readiness(ctx, c, c.Groups[0])
	require.Empty(t, reason)
	require.Equal(t, &override, c.JudgeFor(c.Questions[1], &target.ModelQualityCall))
}

func TestModelQualityJudgeValidationAndOwnership(t *testing.T) {
	for _, mode := range []string{"默认", "题目"} {
		t.Run(mode, func(t *testing.T) {
			s, _, keys, _, _ := qualityFixture()
			ctx := context.Background()
			c, err := s.ConfigV2(ctx)
			require.NoError(t, err)
			id := int64(6)
			call := &ModelQualityCall{GroupID: 8, Protocol: "responses", Model: "judge"}
			if mode == "默认" {
				c.DefaultJudge = call
			} else {
				c.Questions[1].JudgeOverride = call
			}
			require.Error(t, s.SaveConfigV2(ctx, 3, c))
			call.KeyID, call.TimeoutSeconds = &id, 29
			require.Error(t, s.SaveConfigV2(ctx, 3, c))
			call.TimeoutSeconds, call.MaxOutputTokens = 45, 262145
			require.Error(t, s.SaveConfigV2(ctx, 3, c))
			call.MaxOutputTokens = 1024
			call.ExtraBody = map[string]json.RawMessage{"stream": json.RawMessage("true")}
			require.Error(t, s.SaveConfigV2(ctx, 3, c))
			call.ExtraBody = nil
			keys.keys[6].UserID = 12
			err = s.SaveConfigV2(ctx, 3, c)
			require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
			require.Contains(t, infraerrors.Message(err), mode)
			require.Contains(t, infraerrors.Message(err), "密钥不可用")
			keys.keys[6].UserID = 3
			call.GroupID = 7
			require.Error(t, s.SaveConfigV2(ctx, 3, c))
			call.GroupID = 8
			require.NoError(t, s.SaveConfigV2(ctx, 3, c))
			c, err = s.ConfigV2(ctx)
			require.NoError(t, err)
			require.Equal(t, call, c.JudgeFor(c.Questions[1], nil))
			c.Questions[1].Rule.Kind = "string"
			c.Questions[1].Rule.Expected = "答案"
			require.NoError(t, s.SaveConfigV2(ctx, 3, c))
			require.Nil(t, c.Questions[1].JudgeOverride)
		})
	}
}

func TestModelQualityMissingAnswerCannotPass(t *testing.T) {
	for _, answer := range []string{"", "  ", "暂无答案", "正在生成"} {
		verdict, _ := evaluateQualityAnswer(ModelQualityRule{Kind: "number", Expected: "21"}, answer)
		require.Equal(t, "unknown", verdict)
	}
}

func TestModelQualityTimeoutStageAndRequestID(t *testing.T) {
	for _, headers := range []bool{false, true} {
		t.Run(map[bool]string{false: "响应头", true: "正文"}[headers], func(t *testing.T) {
			ids := make(chan string, 1)
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ids <- r.Header.Get("X-Client-Request-Id")
				if headers {
					w.Header().Set("X-Client-Request-Id", "gateway-body-timeout")
					w.WriteHeader(http.StatusOK)
					if err := http.NewResponseController(w).Flush(); err != nil {
						t.Errorf("刷新测试响应头失败：%v", err)
						return
					}
				}
				select {
				case <-r.Context().Done():
				case <-release:
				}
			}))
			defer func() {
				close(release)
				server.Close()
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			client := &qualityProtocolClient{http: server.Client()}
			phase, err := client.Call(ctx, server.URL, "key", ModelQualityCall{Protocol: "messages", Model: "test", MaxOutputTokens: 128000, TimeoutSeconds: 1200}, "", "题目")
			require.ErrorContains(t, err, map[bool]string{false: "等待模型响应头超时", true: "接收模型正文超时"}[headers])
			require.Equal(t, "failed", phase.Status)
			require.NotEmpty(t, phase.RequestID)
			sentID := <-ids
			if headers {
				require.Equal(t, "gateway-body-timeout", phase.RequestID)
				require.NotEqual(t, sentID, phase.RequestID)
			} else {
				require.Equal(t, sentID, phase.RequestID)
			}
			require.NotNil(t, phase.StartedAt)
			require.NotNil(t, phase.FinishedAt)
		})
	}
}

func TestModelQualityUsesGatewayResponseRequestID(t *testing.T) {
	for protocol, payload := range map[string]string{
		"chat_completions": `{"choices":[{"finish_reason":"stop","message":{"content":"21"}}]}`,
		"responses":        `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"21"}]}]}`,
		"messages":         `{"stop_reason":"end_turn","content":[{"type":"text","text":"21"}]}`,
		"gemini":           `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"21"}]}}]}`,
	} {
		t.Run(protocol, func(t *testing.T) {
			for _, status := range []int{http.StatusOK, http.StatusBadGateway} {
				ids := make(chan string, 1)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					ids <- r.Header.Get("X-Client-Request-Id")
					w.Header().Set("X-Client-Request-Id", "gateway-actual-request-id")
					w.WriteHeader(status)
					_, _ = w.Write([]byte(payload))
				}))
				defer server.Close()
				client := &qualityProtocolClient{http: server.Client()}
				phase, err := client.Call(context.Background(), server.URL, "key", ModelQualityCall{Protocol: protocol, Model: "test", MaxOutputTokens: 128000}, "", "题目")
				if status == http.StatusOK {
					require.NoError(t, err)
					require.Equal(t, "21", phase.Answer)
				} else {
					require.Error(t, err)
				}
				require.Equal(t, "gateway-actual-request-id", phase.RequestID)
				require.NotEqual(t, <-ids, phase.RequestID)
			}
		})
	}
}
