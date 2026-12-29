package service

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"

	"golang.org/x/net/http/httpguts"
)

// 请求头覆写变量（magic variables）：覆写值中的 {{name}} 在转发时替换为本次请求的
// 网关身份，用于把"是哪个用户发的请求"逐层上报给上游，便于排错与违规溯源。
//
// 不变式（改动前必读）：
//   - 仅 API Key 账号解析变量。取不到值只跳过当前规则，覆盖组仍清除原有值。
//   - 只有首行显式追加才读取不可信入站值，审计只记录本层成功展开的变量。
//   - 只对管理员配置的模板做替换，替换结果不再二次解析；客户端请求内容永远不参与插值。
const (
	headerOverrideVarOpen  = "{{"
	headerOverrideVarClose = "}}"

	HeaderOverrideVarUserID    = "user_id"
	HeaderOverrideVarAPIKeyID  = "api_key_id"
	HeaderOverrideVarGroupID   = "group_id"
	HeaderOverrideVarRequestID = "request_id"
)

var headerOverrideVariableNames = map[string]struct{}{
	HeaderOverrideVarUserID:    {},
	HeaderOverrideVarAPIKeyID:  {},
	HeaderOverrideVarGroupID:   {},
	HeaderOverrideVarRequestID: {},
}

// HeaderOverrideRequestScope 是一次入站请求的上报身份，以及本次请求实际上报给各账号的
// 请求头记录（供错误记录展示）。由 API Key 认证中间件创建并挂到请求 context。
type HeaderOverrideRequestScope struct {
	userID   int64
	apiKeyID int64
	groupID  int64
	inbound  http.Header // 认证时拍下的只读副本，不参与变量解析。

	mu       sync.Mutex
	attempts map[int64]map[string]headerOverrideReport
}

// expected 仅用于在协议处理结束后核对出站值。只有 reported 可以进入运维记录。
type headerOverrideReport struct {
	reported []string
	expected []string
}

type headerOverrideScopeKey struct{}

type headerOverrideConnectionScopeKey struct{}

// withHeaderOverrideConnectionScope 标记 ctx 用于构造连接级请求头（OpenAI 和 Grok 的 WS 握手）。
// 一条上游连接会承载多次请求，{{request_id}} 在握手头里无法如实表达，因此不解析，
// 含它的规则单独跳过；user_id 等在连接生命周期内稳定的变量照常解析。
func withHeaderOverrideConnectionScope(ctx context.Context) context.Context {
	return context.WithValue(ctx, headerOverrideConnectionScopeKey{}, true)
}

// WithHeaderOverrideRequestScope 把本次请求的网关身份挂到 context。
// 非正数的 ID 视为"无该身份"，对应变量解析失败。
func WithHeaderOverrideRequestScope(ctx context.Context, userID, apiKeyID int64, groupID *int64) context.Context {
	scope := &HeaderOverrideRequestScope{userID: userID, apiKeyID: apiKeyID}
	if groupID != nil {
		scope.groupID = *groupID
	}
	return context.WithValue(ctx, headerOverrideScopeKey{}, scope)
}

// WithHeaderOverrideRequestScopeHeaders 在认证成功后保存受控的入站请求头来源。
// 只保存不在禁止名单中的值，入站值只参与显式 append 的转发，不进入身份审计。
func WithHeaderOverrideRequestScopeHeaders(ctx context.Context, userID, apiKeyID int64, groupID *int64, headers http.Header) context.Context {
	ctx = WithHeaderOverrideRequestScope(ctx, userID, apiKeyID, groupID)
	scope := headerOverrideScopeFromContext(ctx)
	if scope == nil || len(headers) == 0 {
		return ctx
	}
	scope.inbound = make(http.Header)
	for name, values := range headers {
		lower := strings.ToLower(name)
		if !isHeaderOverrideBlockedName(lower) && !isHeaderOverrideAppendBlockedName(lower) {
			scope.inbound[name] = slices.Clone(values)
		}
	}
	return ctx
}

// withoutHeaderOverrideRequestScope 去掉 ctx 中的入站用户身份。
// 用于结果会被跨用户缓存/共享的上游请求（模型列表等）：这类请求不代表某个用户的
// 推理流量，不上报身份；同时避免逐用户/逐请求的头把按请求头分桶的缓存打散。
func withoutHeaderOverrideRequestScope(ctx context.Context) context.Context {
	if headerOverrideScopeFromContext(ctx) == nil {
		return ctx
	}
	return context.WithValue(ctx, headerOverrideScopeKey{}, (*HeaderOverrideRequestScope)(nil))
}

func headerOverrideScopeFromContext(ctx context.Context) *HeaderOverrideRequestScope {
	if ctx == nil {
		return nil
	}
	scope, _ := ctx.Value(headerOverrideScopeKey{}).(*HeaderOverrideRequestScope)
	return scope
}

// 每次构造出站请求都替换该账号的记录，重试不会累计上一次发送的值。
func (s *HeaderOverrideRequestScope) record(accountID int64, audit map[string]headerOverrideReport) {
	if s == nil || accountID <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(audit) == 0 {
		delete(s.attempts, accountID)
		return
	}
	if s.attempts == nil {
		s.attempts = make(map[int64]map[string]headerOverrideReport)
	}
	s.attempts[accountID] = audit
}

// 最终协议头可能覆盖变量，核对时绝不从实际头反推审计值。
func (a *Account) reconcileHeaderOverrideReportedHeaders(ctx context.Context, headers http.Header) {
	scope := headerOverrideScopeFromContext(ctx)
	if a == nil || scope == nil || !a.IsHeaderOverrideEnabled() {
		return
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	for name, report := range scope.attempts[a.ID] {
		if !slices.Equal(headerValuesFold(headers, name), report.expected) {
			delete(scope.attempts[a.ID], name)
		}
	}
}

// 返回脱敏值的独立副本，后续重试不影响已记录的错误事件。
func headerOverrideReportedHeaders(ctx context.Context, accountID int64) map[string][]string {
	scope := headerOverrideScopeFromContext(ctx)
	if scope == nil || accountID <= 0 {
		return nil
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	headers := scope.attempts[accountID]
	if len(headers) == 0 {
		return nil
	}
	out := make(map[string][]string, len(headers))
	for name, report := range headers {
		out[name] = slices.Clone(report.reported)
	}
	return out
}

func headerOverrideHasVariable(value string) bool {
	return strings.Contains(value, headerOverrideVarOpen)
}

// walkHeaderOverrideTemplate 逐段扫描模板：字面量交给 literal，变量名交给 variable。
// 任何 "{{" 都必须构成一个完整的 {{name}}（name 两侧允许空白）；否则返回 false。
// variable 返回 false 时中止并整体返回 false。
func walkHeaderOverrideTemplate(value string, literal func(string), variable func(string) bool) bool {
	rest := value
	for {
		open := strings.Index(rest, headerOverrideVarOpen)
		if open < 0 {
			literal(rest)
			return true
		}
		literal(rest[:open])
		rest = rest[open+len(headerOverrideVarOpen):]
		end := strings.Index(rest, headerOverrideVarClose)
		if end < 0 {
			return false
		}
		if !variable(strings.TrimSpace(rest[:end])) {
			return false
		}
		rest = rest[end+len(headerOverrideVarClose):]
	}
}

// validateHeaderOverrideTemplate 校验覆写值中的变量语法与变量名（保存路径）。
func validateHeaderOverrideTemplate(lowerName, value string) error {
	if !headerOverrideHasVariable(value) {
		return nil
	}
	unknown := ""
	ok := walkHeaderOverrideTemplate(value, func(string) {}, func(name string) bool {
		if _, known := headerOverrideVariableNames[name]; !known {
			unknown = name
			return false
		}
		return true
	})
	if ok {
		return nil
	}
	if unknown != "" {
		return infraerrors.Newf(http.StatusBadRequest, "INVALID_HEADER_OVERRIDE",
			"header %q uses unknown variable %q", lowerName, unknown)
	}
	return infraerrors.Newf(http.StatusBadRequest, "INVALID_HEADER_OVERRIDE",
		"header %q has a malformed variable placeholder", lowerName)
}

// headerOverrideRedactedLiteral 在可记录形态中代替模板的固定文本。
const headerOverrideRedactedLiteral = "…"

// expandHeaderOverrideTemplate 用本次请求的身份替换模板中的变量。
// 任一变量无法解析、或结果不是合法的请求头值时 ok 为 false，调用方必须整条不发送。
//
// loggable 是可写入错误记录的形态，固定文本可能是中转密钥（如 "sk-xxx-{{user_id}}"），
// 不得进入日志：
//   - 模板只有变量时，loggable 就是实际发送的值；
//   - 混有固定文本时，固定文本替换为 "…"，变量写成 name=value 以便辨认。
func expandHeaderOverrideTemplate(ctx context.Context, value string) (expanded, loggable string, ok bool) {
	scope := headerOverrideScopeFromContext(ctx)
	var sent, tagged strings.Builder
	hasLiteral := false
	ok = walkHeaderOverrideTemplate(value, func(literal string) {
		_, _ = sent.WriteString(literal)
		if strings.TrimSpace(literal) != "" {
			hasLiteral = true
			_, _ = tagged.WriteString(headerOverrideRedactedLiteral)
		}
	}, func(name string) bool {
		resolved := resolveHeaderOverrideVariable(ctx, scope, name)
		if resolved == "" {
			return false
		}
		_, _ = sent.WriteString(resolved)
		_, _ = tagged.WriteString(name + "=" + resolved)
		return true
	})
	if !ok {
		return "", "", false
	}
	expanded = strings.TrimSpace(sent.String())
	if expanded == "" || len(expanded) > maxHeaderOverrideValueLength || !httpguts.ValidHeaderFieldValue(expanded) {
		return "", "", false
	}
	if !hasLiteral {
		return expanded, expanded, true
	}
	return expanded, tagged.String(), true
}

func resolveHeaderOverrideVariable(ctx context.Context, scope *HeaderOverrideRequestScope, name string) string {
	// 没有入站用户身份（账号测试、模型同步、探针等后台请求）时一律不解析，
	// 避免把管理端操作的 request_id 当成用户请求上报。
	if scope == nil || scope.userID <= 0 {
		return ""
	}
	positive := func(id int64) string {
		if id <= 0 {
			return ""
		}
		return strconv.FormatInt(id, 10)
	}
	switch name {
	case HeaderOverrideVarUserID:
		return positive(scope.userID)
	case HeaderOverrideVarAPIKeyID:
		return positive(scope.apiKeyID)
	case HeaderOverrideVarGroupID:
		return positive(scope.groupID)
	case HeaderOverrideVarRequestID:
		if connectionScoped, _ := ctx.Value(headerOverrideConnectionScopeKey{}).(bool); connectionScoped {
			return ""
		}
		requestID, _ := ctx.Value(ctxkey.RequestID).(string)
		return sanitizeHeaderOverrideRequestID(requestID)
	default:
		return ""
	}
}

const maxHeaderOverrideRequestIDLength = 128

// sanitizeHeaderOverrideRequestID 约束代入模板的请求 ID。
// 请求 ID 可由客户端通过 X-Request-ID 自带，是变量里唯一受客户端控制的内容：
// 原样代入组合模板（如 "u={{user_id}};r={{request_id}}"）会让客户端借分隔符伪造
// 其它身份字段。因此只保留 [A-Za-z0-9._-]，其余字符替换为 "_" 并限长；
// 不直接丢弃整条请求头，否则客户端可借此让上报头消失。
func sanitizeHeaderOverrideRequestID(requestID string) string {
	requestID = strings.TrimSpace(requestID)
	if len(requestID) > maxHeaderOverrideRequestIDLength {
		requestID = requestID[:maxHeaderOverrideRequestIDLength]
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			return r
		default:
			return '_'
		}
	}, requestID)
}

// supportsHeaderOverrideVariables 报告账号是否允许解析覆写变量：仅 api_key 账号。
func (a *Account) supportsHeaderOverrideVariables() bool {
	return a != nil && a.Type == AccountTypeAPIKey
}

// ValidateHeaderOverrideVariableUsage 在保存路径拒绝非 api_key 账号使用覆写变量。
// 运行时 ApplyHeaderOverrides 仍会独立拦截，这里只是让管理员尽早看到明确的错误。
func ValidateHeaderOverrideVariableUsage(accountType string, credentials map[string]any) error {
	if accountType == AccountTypeAPIKey || credentials == nil {
		return nil
	}
	rules, _ := parseHeaderOverrideRules(credentials, false)
	for _, rule := range rules {
		if headerOverrideHasVariable(rule.Value) {
			return infraerrors.Newf(http.StatusBadRequest, "INVALID_HEADER_OVERRIDE",
				"header %q uses variables, which are only available on API key accounts", rule.Name)
		}
	}
	return nil
}

// 握手会被复用。带变量或保留入站值的头都可能逐请求变化，连接池必须区分它们。
func (a *Account) headerOverrideReportedIdentity(h http.Header) string {
	if !a.supportsHeaderOverrideVariables() {
		return ""
	}
	cached := a.headerOverrides()
	if cached == nil {
		return ""
	}
	var names []string
	for _, group := range cached.groups {
		if group.hasVariable || (group.keepExisting && len(group.values) > 0) {
			names = append(names, group.name)
		}
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		values := headerValuesFold(h, name)
		_, _ = b.WriteString(name)
		_ = b.WriteByte('=')
		// 使用长度前缀，避免值中包含分隔符时产生连接池键碰撞。
		for _, value := range values {
			_, _ = b.WriteString(strconv.Itoa(len(value)))
			_ = b.WriteByte(':')
			_, _ = b.WriteString(value)
			_ = b.WriteByte('|')
		}
		_ = b.WriteByte('\n')
	}
	return b.String()
}

func headerValuesFold(h http.Header, lowerName string) []string {
	// 同一键里的值顺序稳定。多种大小写同时存在时先取线上使用的写法，
	// 其余键按字典序合并，避免 Go 的 map 遍历顺序影响审计和连接复用。
	wire := resolveWireCasing(lowerName)
	values := slices.Clone(h[wire])
	var others []string
	for key := range h {
		if key != wire && strings.EqualFold(key, lowerName) {
			others = append(others, key)
		}
	}
	sort.Strings(others)
	for _, key := range others {
		values = append(values, h[key]...)
	}
	return values
}
