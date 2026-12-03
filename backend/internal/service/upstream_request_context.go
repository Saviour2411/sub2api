package service

import (
	"context"
	"net/http"
)

type upstreamClientContextKey struct{}
type upstreamReadbackContextKey struct{}

// upstreamRequestContext 只解除在途上游对客户端的取消依赖；原取消信号保留给发送门禁。
// 首 Token 守卫、HTTP 响应头超时和响应体关闭仍各自管理本次尝试的生命周期。
func upstreamRequestContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	if ctx.Err() != nil {
		return ctx
	}
	if _, ok := ctx.Value(upstreamClientContextKey{}).(context.Context); ok {
		// 已脱钩后的子 context 可能带有本次尝试的超时，不能再次剥离。
		return ctx
	}
	return context.WithValue(context.WithoutCancel(ctx), upstreamClientContextKey{}, ctx)
}

// upstreamReadbackContext 仅供已生成结果的只读下载，不授权新的生成或重试。
func upstreamReadbackContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, upstreamReadbackContextKey{}, true)
}

// CheckUpstreamRequestDispatch 在实际发送前检查取消；显式标记的只读收尾仍保留本次尝试超时。
func CheckUpstreamRequestDispatch(req *http.Request) error {
	if req == nil {
		return nil
	}
	ctx := req.Context()
	readback, _ := ctx.Value(upstreamReadbackContextKey{}).(bool)
	if readback && (req.Method == http.MethodGet || req.Method == http.MethodHead) {
		return ctx.Err()
	}
	return CheckUpstreamRequestContext(ctx)
}

// CheckUpstreamRequestContext 仅在发送前检查，不能在读取已发出请求的响应时调用。
// 同一请求的重试、参数修正与插件转发也必须经过此门禁，避免断连后继续产生新费用。
func CheckUpstreamRequestContext(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if client, ok := ctx.Value(upstreamClientContextKey{}).(context.Context); ok {
		return client.Err()
	}
	return nil
}
