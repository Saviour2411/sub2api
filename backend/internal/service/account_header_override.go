package service

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"

	"golang.org/x/net/http/httpguts"
)

// 请求头覆写（header override）对 API Key 账号，以及 Grok 的 API Key/OAuth 账号生效。
// header_override_rules 是规范格式，保留顺序、重复名称和每条规则的动作。
const (
	credKeyHeaderOverrideEnabled = "header_override_enabled"
	credKeyHeaderOverrides       = "header_overrides"
	credKeyHeaderOverrideRules   = "header_override_rules"

	HeaderOverrideModeReplace = "replace"
	HeaderOverrideModeAppend  = "append"

	maxHeaderOverrideEntries     = 64
	maxHeaderOverrideNameLength  = 200
	maxHeaderOverrideValueLength = 8192
)

// HeaderOverrideRule 是一条有序的请求头规则。
type HeaderOverrideRule struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Mode  string `json:"mode"`
}

// headerOverrideBlockedNames 禁止覆写的请求头（小写）。
var headerOverrideBlockedNames = map[string]struct{}{
	"host": {}, "content-length": {}, "content-type": {}, "transfer-encoding": {},
	"connection": {}, "keep-alive": {}, "proxy-authenticate": {}, "proxy-authorization": {},
	"proxy-connection": {}, "te": {}, "trailer": {}, "upgrade": {}, "authorization": {},
	"x-api-key": {}, "x-goog-api-key": {}, "cookie": {}, "accept-encoding": {},
	"sec-websocket-key": {}, "sec-websocket-version": {}, "sec-websocket-extensions": {},
	"sec-websocket-protocol": {}, "sec-websocket-accept": {}, "session_id": {},
	"conversation_id": {}, "x-codex-turn-state": {}, "x-codex-turn-metadata": {},
	"chatgpt-account-id": {}, "x-claude-code-session-id": {}, "x-client-request-id": {},
	"x-grok-conv-id": {},
}

// 这些协议头继续使用原来的单值覆写契约，追加会改变客户端身份配对或请求体判断。
var headerOverrideAppendBlockedNames = map[string]struct{}{
	"user-agent": {}, "anthropic-beta": {}, "openai-beta": {}, "originator": {},
	"x-codex-beta-features": {}, "x-opencode-session": {}, "commandcode-session-id": {},
	openAICodexRoutingHintHeader: {},
}

func isHeaderOverrideBlockedName(lowerName string) bool {
	_, blocked := headerOverrideBlockedNames[lowerName]
	return blocked
}

func isHeaderOverrideAppendBlockedName(lowerName string) bool {
	_, blocked := headerOverrideAppendBlockedNames[lowerName]
	return blocked
}

// IsHeaderOverrideEligible 报告账号类型是否支持请求头覆写。
func (a *Account) IsHeaderOverrideEligible() bool {
	if a == nil {
		return false
	}
	switch {
	case a.Platform == PlatformAnthropic, a.Platform == PlatformOpenAI, IsMultiProtocolAPIKeyProvider(a.Platform):
		return a.Type == AccountTypeAPIKey
	case a.Platform == PlatformGrok:
		return a.Type == AccountTypeAPIKey || a.Type == AccountTypeOAuth
	default:
		return false
	}
}

// IsHeaderOverrideEnabled 报告账号是否启用了请求头覆写。
func (a *Account) IsHeaderOverrideEnabled() bool {
	if !a.IsHeaderOverrideEligible() || a.Credentials == nil {
		return false
	}
	enabled, ok := a.Credentials[credKeyHeaderOverrideEnabled].(bool)
	return ok && enabled
}

// 同名规则可以交错出现。只在配置变化时分组，各组内保留原始顺序和首行动作。
type headerOverrideGroup struct {
	name         string
	keepExisting bool
	values       []string
	hasVariable  bool
}

type headerOverrideSnapshot struct {
	credentials uintptr
	signature   uint64
	legacy      bool
	rules       []HeaderOverrideRule
	groups      []headerOverrideGroup
}

// 只缓存 JSONB 反序列化后的两种容器。签名按行计算，可识别切片原地修改和调序，
// 避免每次转发都重新序列化包含静态密钥的整个配置。
func headerOverrideSignature(credentials map[string]any) (signature uint64, legacy, cacheable bool) {
	raw, exists := credentials[credKeyHeaderOverrideRules]
	if !exists {
		m, ok := credentials[credKeyHeaderOverrides].(map[string]any)
		return modelMappingSignature(m), true, ok
	}
	rows, ok := raw.([]any)
	if !ok || len(rows) > maxHeaderOverrideEntries {
		return 0, false, false
	}
	signature = modelMappingSignatureFNVOffset
	for _, row := range rows {
		entry, ok := row.(map[string]any)
		if !ok {
			return 0, false, false
		}
		signature = (signature ^ modelMappingSignature(entry)) * modelMappingSignatureFNVPrime
	}
	return signature, false, true
}

func (a *Account) headerOverrides() *headerOverrideSnapshot {
	if !a.IsHeaderOverrideEnabled() {
		return nil
	}
	ptr := mapPtr(a.Credentials)
	sig, legacy, cacheable := headerOverrideSignature(a.Credentials)
	if cacheable {
		mu := mappingLock(ptr)
		mu.Lock()
		defer mu.Unlock()
		if c := a.headerOverrideCache; c != nil && c.credentials == ptr && c.legacy == legacy && c.signature == sig {
			return c
		}
	}
	rules, _ := parseHeaderOverrideRules(a.Credentials, false)
	snapshot := &headerOverrideSnapshot{credentials: ptr, signature: sig, legacy: legacy, rules: rules}
	indices := make(map[string]int, len(rules))
	for _, rule := range rules {
		i, seen := indices[rule.Name]
		if !seen {
			i = len(snapshot.groups)
			indices[rule.Name] = i
			snapshot.groups = append(snapshot.groups, headerOverrideGroup{
				name: rule.Name, keepExisting: rule.Mode == HeaderOverrideModeAppend,
			})
		}
		if rule.Value != "" {
			group := &snapshot.groups[i]
			group.values = append(group.values, rule.Value)
			group.hasVariable = group.hasVariable || headerOverrideHasVariable(rule.Value)
		}
	}
	if cacheable {
		a.headerOverrideCache = snapshot
	}
	return snapshot
}

// GetHeaderOverrideRules 返回副本，调用方不能修改账号的共享规则缓存。
func (a *Account) GetHeaderOverrideRules() []HeaderOverrideRule {
	if cached := a.headerOverrides(); cached != nil {
		return slices.Clone(cached.rules)
	}
	return nil
}

// GetHeaderOverrides 只返回旧版可表达的非空覆盖项。
func (a *Account) GetHeaderOverrides() map[string]string {
	cached := a.headerOverrides()
	if cached == nil {
		return nil
	}
	var values map[string]string
	for _, rule := range cached.rules {
		if rule.Mode == HeaderOverrideModeReplace && rule.Value != "" {
			if values == nil {
				values = make(map[string]string)
			}
			values[rule.Name] = rule.Value
		}
	}
	return values
}

// HeaderOverrideValue 供 anthropic-beta 等协议逻辑提前读取静态单值覆写。
func (a *Account) HeaderOverrideValue(name string) (string, bool) {
	if cached := a.headerOverrides(); cached != nil {
		name = strings.ToLower(strings.TrimSpace(name))
		for _, rule := range cached.rules {
			if rule.Name == name && rule.Mode == HeaderOverrideModeReplace && rule.Value != "" && !headerOverrideHasVariable(rule.Value) {
				return rule.Value, true
			}
		}
	}
	return "", false
}

// ApplyHeaderOverrides 以同名首行决定是否保留已有值。每组只读取一次入站头，
// 不经过逗号拆分、拼接或配置值去重。空白占位不参与发送。
func (a *Account) ApplyHeaderOverrides(ctx context.Context, h http.Header) {
	if h == nil {
		return
	}
	cached := a.headerOverrides()
	if cached == nil {
		return
	}
	scope := headerOverrideScopeFromContext(ctx)
	var audit map[string]headerOverrideReport
	for _, group := range cached.groups {
		if len(group.values) == 0 {
			continue
		}
		var values, reported []string
		if group.keepExisting {
			values = headerValuesFold(h, group.name)
			if scope != nil {
				values = mergeHeaderOverrideInboundValues(values, headerValuesFold(scope.inbound, group.name))
			}
		}
		for _, template := range group.values {
			if !headerOverrideHasVariable(template) {
				values = append(values, template)
				continue
			}
			if !a.supportsHeaderOverrideVariables() {
				continue
			}
			value, loggable, ok := expandHeaderOverrideTemplate(ctx, template)
			if ok {
				values = append(values, value)
				reported = append(reported, loggable)
			}
		}
		// 覆盖组即使全部展开失败也必须移除客户端的同名头，包括非常规大小写。
		for existing := range h {
			if strings.EqualFold(existing, group.name) {
				delete(h, existing)
			}
		}
		if len(values) > 0 {
			h[resolveWireCasing(group.name)] = values
		}
		if len(reported) > 0 {
			if audit == nil {
				audit = make(map[string]headerOverrideReport)
			}
			audit[group.name] = headerOverrideReport{reported: reported, expected: slices.Clone(values)}
		}
	}
	scope.record(a.ID, audit)
}

// 同一客户端值可能已由白名单复制。逐个抵消已存在的次数，保留客户端真正的重复值。
func mergeHeaderOverrideInboundValues(existing, inbound []string) []string {
	if len(inbound) == 0 {
		return existing
	}
	result := existing
	counts := make(map[string]int, len(existing))
	for _, value := range existing {
		counts[value]++
	}
	for _, value := range inbound {
		if counts[value] > 0 {
			counts[value]--
			continue
		}
		result = append(result, value)
	}
	return result
}

// NormalizeHeaderOverrideCredentials 校验规范规则，并同时写入旧对象兼容投影。
func NormalizeHeaderOverrideCredentials(credentials map[string]any) error {
	if credentials == nil {
		return nil
	}
	if raw, ok := credentials[credKeyHeaderOverrideEnabled]; ok && raw != nil {
		enabled, isBool := raw.(bool)
		if !isBool {
			return infraerrors.New(http.StatusBadRequest, "INVALID_HEADER_OVERRIDE", "header_override_enabled must be a boolean")
		}
		if !enabled {
			delete(credentials, credKeyHeaderOverrideRules)
			delete(credentials, credKeyHeaderOverrides)
			return nil
		}
	}
	if _, ok := credentials[credKeyHeaderOverrideRules]; !ok && credentials[credKeyHeaderOverrides] == nil {
		return nil
	}
	rules, err := parseHeaderOverrideRules(credentials, true)
	if err != nil {
		return err
	}
	serialized := make([]any, 0, len(rules))
	projection := make(map[string]any)
	for _, rule := range rules {
		serialized = append(serialized, map[string]any{"name": rule.Name, "value": rule.Value, "mode": rule.Mode})
		if rule.Mode == HeaderOverrideModeReplace {
			projection[rule.Name] = rule.Value
		}
	}
	credentials[credKeyHeaderOverrideRules] = serialized
	credentials[credKeyHeaderOverrides] = projection
	return nil
}

// parseHeaderOverrideRules 保存时严格校验。转发时跳过非法字段，但保留无法展开的
// 存量变量模板，让覆盖组仍然能删除客户端提供的同名值。
func parseHeaderOverrideRules(credentials map[string]any, strict bool) ([]HeaderOverrideRule, error) {
	raw, canonical := credentials[credKeyHeaderOverrideRules]
	if !canonical {
		raw = credentials[credKeyHeaderOverrides]
	}
	entries, err := decodeHeaderOverrideRules(raw, canonical, strict)
	if err != nil {
		return nil, err
	}
	if len(entries) > maxHeaderOverrideEntries {
		return nil, infraerrors.Newf(http.StatusBadRequest, "INVALID_HEADER_OVERRIDE", "请求头规则最多允许 %d 条", maxHeaderOverrideEntries)
	}
	seen := make(map[string]bool, len(entries))
	rules := entries[:0]
	for _, rule := range entries {
		if rule.Mode != HeaderOverrideModeReplace && rule.Mode != HeaderOverrideModeAppend {
			if strict {
				return nil, infraerrors.New(http.StatusBadRequest, "INVALID_HEADER_OVERRIDE", "请求头动作只能是 replace 或 append")
			}
			continue
		}
		name, value, err := normalizeHeaderOverrideEntry(rule.Name, rule.Value)
		if err != nil {
			if strict {
				return nil, err
			}
			continue
		}
		switch {
		case name == "":
			continue
		case rule.Mode == HeaderOverrideModeAppend && isHeaderOverrideAppendBlockedName(name):
			err = infraerrors.Newf(http.StatusBadRequest, "INVALID_HEADER_OVERRIDE", "请求头 %q 仅支持覆盖", name)
		case seen[name] && rule.Mode != HeaderOverrideModeAppend:
			err = infraerrors.Newf(http.StatusBadRequest, "INVALID_HEADER_OVERRIDE", "请求头 %q 的后续规则只能追加", name)
		case strict:
			err = validateHeaderOverrideTemplate(name, value)
		}
		if err != nil {
			if strict {
				return nil, err
			}
			continue
		}
		seen[name] = true
		rules = append(rules, HeaderOverrideRule{Name: name, Value: value, Mode: rule.Mode})
	}
	return rules, nil
}

func decodeHeaderOverrideRules(raw any, canonical, strict bool) ([]HeaderOverrideRule, error) {
	if !canonical {
		var entries map[string]any
		switch m := raw.(type) {
		case map[string]any:
			entries = m
		case map[string]string:
			entries = make(map[string]any, len(m))
			for k, v := range m {
				entries[k] = v
			}
		case nil:
			return nil, nil
		default:
			return nil, infraerrors.New(http.StatusBadRequest, "INVALID_HEADER_OVERRIDE", "header_overrides 必须是请求头对象")
		}
		rules := make([]HeaderOverrideRule, 0, len(entries))
		for _, name := range slices.Sorted(maps.Keys(entries)) {
			value, ok := entries[name].(string)
			if !ok {
				if strict {
					return nil, infraerrors.Newf(http.StatusBadRequest, "INVALID_HEADER_OVERRIDE", "请求头 %q 的值必须为字符串", name)
				}
				continue
			}
			rules = append(rules, HeaderOverrideRule{Name: name, Value: value, Mode: HeaderOverrideModeReplace})
		}
		return rules, nil
	}
	// JSON 反序列化使用 []any，内部调用也可直接传入规则或映射切片。
	var rows []any
	switch v := raw.(type) {
	case []any:
		rows = v
	case []HeaderOverrideRule:
		return slices.Clone(v), nil
	case []map[string]any:
		rows = make([]any, len(v))
		for i := range v {
			rows[i] = v[i]
		}
	default:
		return nil, infraerrors.New(http.StatusBadRequest, "INVALID_HEADER_OVERRIDE", "header_override_rules 必须是规则数组")
	}
	rules := make([]HeaderOverrideRule, 0, len(rows))
	for i, item := range rows {
		entry, _ := item.(map[string]any)
		name, nameOK := entry["name"].(string)
		value, valueOK := entry["value"].(string)
		mode, modeOK := entry["mode"].(string)
		if !nameOK || !valueOK || !modeOK {
			if strict {
				return nil, infraerrors.Newf(http.StatusBadRequest, "INVALID_HEADER_OVERRIDE", "第 %d 条请求头规则需要字符串 name、value 和 mode", i+1)
			}
			continue
		}
		rules = append(rules, HeaderOverrideRule{Name: name, Value: value, Mode: mode})
	}
	return rules, nil
}

func normalizeHeaderOverrideEntry(name, value string) (string, string, error) {
	lowerName := strings.ToLower(strings.TrimSpace(name))
	value = strings.TrimSpace(value)
	if lowerName == "" {
		if value == "" {
			return "", "", nil
		}
		return "", "", infraerrors.New(http.StatusBadRequest, "INVALID_HEADER_OVERRIDE", "header name must not be empty")
	}
	if len(lowerName) > maxHeaderOverrideNameLength {
		return "", "", infraerrors.Newf(http.StatusBadRequest, "INVALID_HEADER_OVERRIDE", "header name %q exceeds %d characters", lowerName, maxHeaderOverrideNameLength)
	}
	if !httpguts.ValidHeaderFieldName(lowerName) {
		return "", "", infraerrors.Newf(http.StatusBadRequest, "INVALID_HEADER_OVERRIDE", "invalid header name %q", lowerName)
	}
	if isHeaderOverrideBlockedName(lowerName) {
		return "", "", infraerrors.Newf(http.StatusBadRequest, "INVALID_HEADER_OVERRIDE", "header %q is not allowed to be overridden", lowerName)
	}
	if len(value) > maxHeaderOverrideValueLength {
		return "", "", infraerrors.Newf(http.StatusBadRequest, "INVALID_HEADER_OVERRIDE", "header %q value exceeds %d characters", lowerName, maxHeaderOverrideValueLength)
	}
	if !httpguts.ValidHeaderFieldValue(value) {
		return "", "", infraerrors.Newf(http.StatusBadRequest, "INVALID_HEADER_OVERRIDE", "header %q has an invalid value", lowerName)
	}
	return lowerName, value, nil
}
