package service

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

func newLocalAuditStopTestService(t *testing.T) *ContentModerationService {
	t.Helper()
	t.Setenv("DATA_DIR", t.TempDir())
	cfg := defaultContentModerationConfig()
	cfg.LocalAuditEnabled = true
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	svc := NewContentModerationService(&contentModerationTestSettingRepo{values: map[string]string{
		SettingKeyRiskControlEnabled:      "true",
		SettingKeyContentModerationConfig: string(raw),
	}}, nil, nil, nil, nil, nil, nil, nil)
	t.Cleanup(svc.Stop)
	return svc
}

func localAuditStopTestInput(id string) ContentModerationLocalAuditInput {
	return ContentModerationLocalAuditInput{
		RequestID: id,
		Endpoint:  "/v1/chat/completions",
		Model:     "gpt-test",
		Protocol:  ContentModerationProtocolOpenAIChat,
		Body:      []byte(`{"messages":[{"role":"user","content":"停止前审计落盘"}]}`),
	}
}

func requireLocalAuditStoppedAndPersisted(t *testing.T, svc *ContentModerationService) {
	t.Helper()
	require.True(t, svc.stopped())
	require.Zero(t, svc.localAuditActive.Load())
	require.Zero(t, svc.localAuditErrors.Load())
	require.Empty(t, svc.localAuditQueue)
	require.Equal(t, svc.localAuditEnqueued.Load(), svc.localAuditWritten.Load())
	_, page, err := svc.ListLocalAuditRecords(context.Background(), ContentModerationLocalAuditListFilter{
		Pagination: pagination.PaginationParams{Page: 1, PageSize: 100},
	})
	require.NoError(t, err)
	require.Equal(t, svc.localAuditEnqueued.Load(), page.Total, "已接收任务必须真实落盘")
}

func TestContentModerationLocalAuditStopDrainsAcceptedRecords(t *testing.T) {
	svc := newLocalAuditStopTestService(t)
	for i := range 16 {
		svc.RecordSuccessfulConversation(context.Background(), localAuditStopTestInput(fmt.Sprint(i)))
	}
	require.Equal(t, int64(16), svc.localAuditEnqueued.Load())
	svc.Stop()
	requireLocalAuditStoppedAndPersisted(t, svc)
	svc.RecordSuccessfulConversation(context.Background(), localAuditStopTestInput("停止后"))
	require.Equal(t, int64(16), svc.localAuditEnqueued.Load())
	release, accepted := svc.TryBeginLocalAuditCapture(context.Background(), localAuditStopTestInput("停止后采集"))
	require.False(t, accepted)
	release()
	svc.Stop()
}

func TestContentModerationLocalAuditConcurrentStopAndEnqueue(t *testing.T) {
	svc := newLocalAuditStopTestService(t)
	svc.RecordSuccessfulConversation(context.Background(), localAuditStopTestInput("首条"))
	start := make(chan struct{})
	var writers, stoppers sync.WaitGroup
	for worker := range 8 {
		writers.Add(1)
		go func() {
			defer writers.Done()
			<-start
			for i := range 16 {
				svc.RecordSuccessfulConversation(context.Background(), localAuditStopTestInput(fmt.Sprintf("%d-%d", worker, i)))
			}
		}()
	}
	for range 4 {
		stoppers.Add(1)
		go func() {
			defer stoppers.Done()
			<-start
			svc.Stop()
		}()
	}
	close(start)
	writers.Wait()
	stoppers.Wait()
	require.GreaterOrEqual(t, svc.localAuditEnqueued.Load(), int64(1))
	requireLocalAuditStoppedAndPersisted(t, svc)
}
