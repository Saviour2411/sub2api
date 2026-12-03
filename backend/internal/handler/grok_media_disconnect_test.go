//go:build unit

package handler

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func disconnectedVideoContext(ctx context.Context, platform, method string) (*gin.Context, *httptest.ResponseRecorder) {
	c, w := grokMediaSlotContext(ctx, method == http.MethodPost)
	if platform == service.PlatformOpenAI {
		key, _ := middleware.GetAPIKeyFromContext(c)
		key.Group.Platform = platform
		body := ""
		if method == http.MethodPost {
			body = `{"model":"doubao-seedance","content":[{"type":"text","text":"test"}]}`
		}
		c.Request = httptest.NewRequest(method, "/api/v3/contents/generations/tasks", strings.NewReader(body)).WithContext(ctx)
		c.Params = gin.Params{{Key: "task_id", Value: "task"}}
	}
	return c, w
}

func forwardDisconnectedVideo(h *OpenAIGatewayHandler, c *gin.Context, platform string) {
	if platform == service.PlatformOpenAI {
		h.SeedanceTasks(c)
	} else if c.Request.Method == http.MethodPost {
		h.GrokVideoGeneration(c)
	} else {
		h.GrokVideoStatus(c)
	}
}

func TestVideoCreateDisconnectPersistsOwnershipAndPending(t *testing.T) {
	for _, platform := range []string{service.PlatformGrok, service.PlatformOpenAI} {
		t.Run(platform, func(t *testing.T) {
			h, slots, bindings, upstream := newGrokMediaSlotHandler(t, false, false, platform)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			upstream.call = func(req *http.Request, _ int64) (*http.Response, error) {
				cancel()
				require.NoError(t, req.Context().Err())
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"id":"task","request_id":"task","status":"queued"}`))}, nil
			}
			c, _ := disconnectedVideoContext(ctx, platform, http.MethodPost)
			forwardDisconnectedVideo(h, c, platform)
			require.ErrorIs(t, ctx.Err(), context.Canceled)
			require.Positive(t, bindings.writes)
			require.Len(t, bindings.pending, 1, "任务接受后即使客户离开也必须保存归属和计费快照")
			require.Empty(t, bindings.billed, "上游尚未生成完成，不能预先计费")
			slots.assertReleased(t)
		})
	}
}

func TestVideoCompletionDisconnectRecordsOnce(t *testing.T) {
	for _, platform := range []string{service.PlatformGrok, service.PlatformOpenAI} {
		t.Run(platform, func(t *testing.T) {
			h, slots, bindings, upstream := newGrokMediaSlotHandler(t, false, false, platform)
			upstream.call = func(*http.Request, int64) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"id":"task","request_id":"task","status":"queued"}`))}, nil
			}
			create, _ := disconnectedVideoContext(context.Background(), platform, http.MethodPost)
			forwardDisconnectedVideo(h, create, platform)
			require.Len(t, bindings.pending, 1)
			for i := range 2 {
				ctx, cancel := context.WithCancel(context.Background())
				upstream.call = func(req *http.Request, _ int64) (*http.Response, error) {
					cancel()
					require.NoError(t, req.Context().Err())
					body := `{"request_id":"task","status":"done","video":{"url":"https://vidgen.x.ai/video.mp4","duration":6}}`
					if platform == service.PlatformOpenAI {
						body = `{"id":"task","status":"succeeded","usage":{"completion_tokens":12345}}`
					}
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
				}
				c, _ := disconnectedVideoContext(ctx, platform, http.MethodGet)
				forwardDisconnectedVideo(h, c, platform)
				cancel()
				require.Len(t, bindings.billed, 1, "第 %d 次观察完成状态", i+1)
				require.Len(t, bindings.usage.logs, 1, "断连不丢用量，重复查询也不能重复记录")
				slots.assertReleased(t)
			}
		})
	}
}

type disconnectedMediaWriter struct {
	gin.ResponseWriter
	cancel context.CancelFunc
}

func (w *disconnectedMediaWriter) Write([]byte) (int, error) {
	w.cancel()
	return 0, errors.New("client disconnected")
}

func (w *disconnectedMediaWriter) WriteString(value string) (int, error) {
	return w.Write([]byte(value))
}

func TestVideoContentWriteFailureRecordsKnownCompletion(t *testing.T) {
	h, slots, bindings, upstream := newGrokMediaSlotHandler(t, false, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	upstream.call = func(req *http.Request, _ int64) (*http.Response, error) {
		body := `{"request_id":"task","status":"done","video":{"url":"https://vidgen.x.ai/video.mp4","duration":6}}`
		if req.URL.Host == "vidgen.x.ai" {
			body = "video-payload"
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/octet-stream"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	c, _ := grokMediaSlotContext(ctx, false)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/task/content", nil).WithContext(ctx)
	c.Writer = &disconnectedMediaWriter{ResponseWriter: c.Writer, cancel: cancel}
	h.GrokVideoContent(c)
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.Len(t, bindings.billed, 1)
	require.Len(t, bindings.usage.logs, 1)
	require.Equal(t, service.StableGrokVideoBillingRequestID("task"), bindings.usage.logs[0].RequestID)
	slots.assertReleased(t)
}

func TestVideoBillingClaimReleaseAfterTaskDeadline(t *testing.T) {
	h, _, bindings, _ := newGrokMediaSlotHandler(t, false, false)
	claimed, err := h.gatewayService.ClaimGrokVideoBilling(context.Background(), "task", 10, 20)
	require.NoError(t, err)
	require.True(t, claimed)
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
	require.NoError(t, h.gatewayService.ReleaseGrokVideoBilling(ctx, "task", 10, 20))
	require.Empty(t, bindings.billed)
	claimed, err = h.gatewayService.ClaimGrokVideoBilling(context.Background(), "task", 10, 20)
	require.NoError(t, err)
	require.True(t, claimed, "扣费失败后应允许后续查询重新领取扣费占位")
}
