package service

import (
	"errors"
	"net/http"
)

func isOpenAIRequestSentPluginError(err error) bool {
	var pluginErr *PluginTransportError
	return errors.As(err, &pluginErr) && pluginErr.RequestSent
}

// finishOpenAIUpstreamAttemptError 让“插件已发出请求”的不确定结果优先于
// 同时到达的首 Token 超时，避免把不可重放错误改写成可换号错误。
func finishOpenAIUpstreamAttemptError(attempt *firstTokenAttempt, err error) error {
	if attempt == nil {
		return err
	}
	attemptErr := attempt.finishRequestError(err)
	if isOpenAIRequestSentPluginError(err) {
		return err
	}
	return attemptErr
}

func (s *OpenAIGatewayService) SetPluginManager(manager *PluginManager) {
	s.pluginManager = manager
}

// doOpenAIUpstream 只在 OpenAI OAuth 能力绑定已启用时把真实请求交给插件。
// 插件返回标准 http.Response，响应解析、错误映射、SSE 和计费仍由现有核心链处理。
func (s *OpenAIGatewayService) doOpenAIUpstream(request *http.Request, proxyURL string, account *Account) (*http.Response, error) {
	if err := CheckUpstreamRequestDispatch(request); err != nil {
		return nil, err
	}
	if s.pluginManager != nil {
		response, handled, err := s.pluginManager.RoundTripOpenAIOAuth(request.Context(), request, proxyURL, account)
		if handled {
			return response, err
		}
	}
	// Compress only what goes over the wire, after every step that reads or
	// rewrites the body (including plugins) has run.
	if err := applyCodexRequestCompression(request, account); err != nil {
		return nil, err
	}
	return s.httpUpstream.Do(request, proxyURL, account.ID, account.Concurrency)
}

// doOpenAIAccountTestUpstream 让 OpenAI OAuth 账号测试与真实转发使用同一插件路径。
// API Key 和未命中插件的账号保持各自原有的 HTTPUpstream 行为。
func (s *AccountTestService) doOpenAIAccountTestUpstream(
	request *http.Request,
	proxyURL string,
	account *Account,
	useTLSFallback bool,
) (*http.Response, error) {
	return withFirstTokenRecoveryProbe(request, account, func(guarded *http.Request) (*http.Response, error) {
		return s.doOpenAIAccountTestUpstreamWithoutGuard(guarded, proxyURL, account, useTLSFallback)
	})
}

func (s *AccountTestService) doOpenAIAccountTestUpstreamWithoutGuard(request *http.Request, proxyURL string, account *Account, useTLSFallback bool) (*http.Response, error) {
	if s.pluginManager != nil {
		response, handled, err := s.pluginManager.RoundTripOpenAIOAuth(request.Context(), request, proxyURL, account)
		if handled {
			return response, err
		}
	}
	if useTLSFallback {
		return s.httpUpstream.DoWithTLS(
			request,
			proxyURL,
			account.ID,
			account.Concurrency,
			s.tlsFPProfileService.ResolveTLSProfile(account),
		)
	}
	return s.httpUpstream.Do(request, proxyURL, account.ID, account.Concurrency)
}
