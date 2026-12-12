package repository

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestModelQualitySameModelSnapshots(t *testing.T) {
	db := qualityV2Postgres(t, true)
	repo := &modelQualityRepository{db: db}
	ctx := context.Background()
	config := qualityV2ConfigForTest(t, repo)
	config.Groups[0].Targets[1].QuestionIDs = []string{"art"}
	config.Groups[0].Targets[1].Model = "claude-test"
	config.Groups[0].Targets[1].Protocol = "messages"
	config.Groups[0].Targets[1].TimeoutSeconds = 1200
	require.NoError(t, repo.StartQualityV2Round(ctx, config, config.Groups[0], "分组", true))
	rows, err := db.Query("SELECT specification,result FROM model_quality_v2_tasks WHERE question_id='art'")
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	count := 0
	for rows.Next() {
		var specRaw, resultRaw []byte
		require.NoError(t, rows.Scan(&specRaw, &resultRaw))
		var spec service.ModelQualitySpecification
		var result service.ModelQualityV2Test
		require.NoError(t, json.Unmarshal(specRaw, &spec))
		require.NoError(t, json.Unmarshal(resultRaw, &result))
		require.Equal(t, spec.Target.ModelQualityCall, *spec.Question.Rule.Judge)
		require.Equal(t, spec.Target.Model, result.JudgeModel)
		require.Equal(t, spec.Target.Protocol, result.JudgeProtocol)
		count++
	}
	require.NoError(t, rows.Err())
	require.Equal(t, 2, count)
}

func TestModelQualitySharedAndQuestionJudgeSnapshots(t *testing.T) {
	db := qualityV2Postgres(t, true)
	repo := &modelQualityRepository{db: db}
	ctx := context.Background()
	c := qualityV2ConfigForTest(t, repo)
	key, otherKey := int64(91), int64(92)
	shared := service.ModelQualityCall{GroupID: 8, OwnerID: 1, KeyID: &key, Protocol: "messages", Model: "shared", ReasoningEffort: "high", MaxOutputTokens: 4096, TimeoutSeconds: 180}
	override := service.ModelQualityCall{GroupID: 9, OwnerID: 1, KeyID: &otherKey, Protocol: "gemini", Model: "special", ReasoningEffort: "low", MaxOutputTokens: 512, TimeoutSeconds: 45}
	c.DefaultJudge = &shared
	special := c.Questions[1]
	special.ID = "special"
	special.JudgeOverride = &override
	c.Questions = append(c.Questions, special)
	for _, id := range []int64{7, 10} {
		target := c.Groups[0].Targets[0]
		target.GroupID = id
		target.QuestionIDs = []string{"number", "art", "special"}
		if id == 7 {
			c.Groups[0].Targets = []service.ModelQualityTarget{target}
		} else {
			target.ID, target.Model = "other", "other-model"
			c.Groups = append(c.Groups, service.ModelQualityV2GroupConfig{GroupID: id, Targets: []service.ModelQualityTarget{target}, IntervalMinutes: 60})
		}
	}
	require.NoError(t, repo.SaveQualityV2Config(ctx, c))
	c, err := repo.QualityV2Config(ctx)
	require.NoError(t, err)
	for _, group := range c.Groups {
		require.NoError(t, repo.StartQualityV2Round(ctx, c, group, "检测组", true))
	}
	// 修改后续配置，已排队的任务仍然按各自的模型和密钥执行。
	c.DefaultJudge.Model = "changed"
	c.Questions[2].JudgeOverride = nil
	require.NoError(t, repo.SaveQualityV2Config(ctx, c))
	rows, err := db.Query("SELECT specification,result FROM model_quality_v2_tasks")
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	seen := map[int64]int{}
	for rows.Next() {
		var raw, resultRaw []byte
		require.NoError(t, rows.Scan(&raw, &resultRaw))
		var spec service.ModelQualitySpecification
		var result service.ModelQualityV2Test
		require.NoError(t, json.Unmarshal(raw, &spec))
		require.NoError(t, json.Unmarshal(resultRaw, &result))
		seen[spec.Target.GroupID]++
		require.Nil(t, spec.Question.JudgeOverride)
		if spec.Question.ID == "number" {
			require.Nil(t, spec.Question.Rule.Judge)
			require.Empty(t, result.JudgeModel)
			continue
		}
		want := shared
		if spec.Question.ID == "special" {
			want = override
		}
		require.Equal(t, &want, spec.Question.Rule.Judge)
		require.Equal(t, want.Model, result.JudgeModel)
		require.Equal(t, want.Protocol, result.JudgeProtocol)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, map[int64]int{7: 3, 10: 3}, seen)
}
