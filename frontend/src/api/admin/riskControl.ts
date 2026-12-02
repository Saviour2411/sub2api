import { apiClient } from '../client'

export type ModerationMode = 'off' | 'observe' | 'pre_block'
export type ModerationEngine = 'openai' | 'typesafe'
export interface ModerationEngineMeta {
  engine: ModerationEngine
  model: string
  rules_version: string
  skipped_images: number
}
export type KeywordBlockingMode = 'keyword_only' | 'keyword_and_api' | 'api_only'
export type ContentModerationModelFilterType = 'all' | 'include' | 'exclude'

export interface ContentModerationModelFilter {
  type: ContentModerationModelFilterType
  models: string[]
}

export interface ContentModerationExcludedAccount {
  id: number
  name: string
  platform: string
  type: string
}

export interface SearchContentModerationAccountsParams {
  search?: string
  all_groups?: boolean
  group_ids?: number[]
  limit?: number
}

export interface ContentModerationConfig {
  engine?: ModerationEngine
  engine_configs?: Record<ModerationEngine, ContentModerationConfig>
  enabled: boolean
  mode: ModerationMode
  base_url: string
  model: string
  proxy_id: number | null
  api_key_configured: boolean
  api_key_masked: string
  api_key_count: number
  api_key_masks: string[]
  api_key_statuses: ContentModerationAPIKeyStatus[]
  timeout_ms: number
  sample_rate: number
  all_groups: boolean
  group_ids: number[]
  excluded_account_ids: number[]
  excluded_accounts: ContentModerationExcludedAccount[]
  record_non_hits: boolean
  thresholds: Record<string, number>
  worker_count: number
  queue_size: number
  block_status: number
  block_message: string
  email_on_hit: boolean
  auto_ban_enabled: boolean
  ban_threshold: number
  violation_window_hours: number
  retry_count: number
  hit_retention_days: number
  non_hit_retention_days: number
  pre_hash_check_enabled: boolean
  blocked_keywords: string[]
  keyword_blocking_mode: KeywordBlockingMode
  model_filter: ContentModerationModelFilter
  cyber_policy_exclude_from_ban_count: boolean
  local_audit_enabled?: boolean
  local_audit_max_storage_gb?: number
  local_audit_scene_policy?: ContentModerationLocalAuditScenePolicy
  local_audit_exclude_image_generation?: boolean
  local_audit_programming_client_patterns?: string[]
  local_audit_programming_tool_patterns?: string[]
  local_audit_max_capture_concurrency?: number
  local_audit_storage_path?: string
}

export type ContentModerationLocalAuditScenePolicy = 'all' | 'programming_only'

export interface ContentModerationLocalAuditMetadata {
  id: string
  request_id: string
  session_id: string
  client_session_id?: string
  session_source?: string
  user_id?: number
  user_email: string
  api_key_id?: number
  api_key_name: string
  group_id?: number
  group_name: string
  endpoint: string
  provider: string
  model: string
  upstream_model?: string
  protocol: string
  response_id?: string
  previous_response_id?: string
  scene?: string
  scene_signals?: string[]
  input_tool_call_count: number
  output_tool_call_count: number
  file_read_count: number
  file_write_count: number
  stream: boolean
  system_prompt_excerpt: string
  message_count: number
  tool_count: number
  tool_call_count: number
  tool_result_count: number
  file_size_bytes: number
  created_at: string
}

export interface ContentModerationLocalAuditRecord extends ContentModerationLocalAuditMetadata {
  user_agent?: string
  originator?: string
  system_prompt?: unknown
  messages?: unknown
  tools?: unknown
  tool_calls?: unknown[]
  tool_results?: unknown[]
  assistant_output?: unknown
  output_tool_calls?: unknown[]
  output_tool_results?: unknown[]
  usage?: unknown
  raw_request?: unknown
  raw_response?: unknown
  [key: string]: unknown
}

export interface ContentModerationLocalAuditStats {
  enabled: boolean
  storage_path: string
  max_storage_gb: number
  capture_max_concurrency: number
  response_capture_limit_bytes: number
  retained_bytes: number
  retained_records: number
  queue_size: number
  queue_length: number
  capture_active: number
  overload_active: boolean
  overload_skipped: number
  active: number
  enqueued: number
  dropped: number
  written: number
  errors: number
  last_cleanup_at?: string
  last_cleanup_deleted: number
  last_cleanup_deleted_bytes: number
}

export type ContentModerationAPIKeyStatusValue = 'unknown' | 'ok' | 'error' | 'frozen'

export interface ContentModerationAPIKeyStatus {
  index: number
  key_hash: string
  masked: string
  status: ContentModerationAPIKeyStatusValue
  failure_count: number
  success_count: number
  last_error: string
  last_checked_at?: string
  frozen_until?: string
  last_latency_ms: number
  last_http_status: number
  last_tested: boolean
  configured: boolean
}

export interface TestContentModerationAPIKeysPayload {
  engine?: ModerationEngine
  thresholds?: Record<string, number>
  api_keys?: string[]
  base_url?: string
  model?: string
  timeout_ms?: number
  // null/undefined 沿用已保存配置的代理；0 强制直连；>0 指定代理
  proxy_id?: number
  prompt?: string
  images?: string[]
}

export interface TestContentModerationAPIKeysResponse {
  items: ContentModerationAPIKeyStatus[]
  audit_result?: ContentModerationTestAuditResult
  image_count: number
}

export interface ContentModerationTestAuditResult {
  engine_meta?: ModerationEngineMeta
  flagged: boolean
  highest_category: string
  highest_score: number
  composite_score: number
  category_scores: Record<string, number>
  thresholds: Record<string, number>
}

export interface UpdateContentModerationConfig {
  engine?: ModerationEngine
  engine_configs?: Partial<Record<ModerationEngine, UpdateModerationEngineConfig>>
  enabled?: boolean
  mode?: ModerationMode
  base_url?: string
  model?: string
  // undefined 不修改；0 清除（直连）；>0 指定代理
  proxy_id?: number
  api_key?: string
  api_keys?: string[]
  api_keys_mode?: 'append' | 'replace'
  delete_api_key_hashes?: string[]
  clear_api_key?: boolean
  timeout_ms?: number
  sample_rate?: number
  all_groups?: boolean
  group_ids?: number[]
  excluded_account_ids?: number[]
  record_non_hits?: boolean
  thresholds?: Record<string, number>
  worker_count?: number
  queue_size?: number
  block_status?: number
  block_message?: string
  email_on_hit?: boolean
  auto_ban_enabled?: boolean
  ban_threshold?: number
  violation_window_hours?: number
  retry_count?: number
  hit_retention_days?: number
  non_hit_retention_days?: number
  pre_hash_check_enabled?: boolean
  blocked_keywords?: string[]
  keyword_blocking_mode?: KeywordBlockingMode
  model_filter?: ContentModerationModelFilter
  cyber_policy_exclude_from_ban_count?: boolean
  local_audit_enabled?: boolean
  local_audit_max_storage_gb?: number
  local_audit_scene_policy?: ContentModerationLocalAuditScenePolicy
  local_audit_exclude_image_generation?: boolean
  local_audit_programming_client_patterns?: string[]
  local_audit_programming_tool_patterns?: string[]
  local_audit_max_capture_concurrency?: number
  local_audit_storage_path?: string
}

export interface ContentModerationRuntimeStatus {
  engine?: ModerationEngine
  enabled: boolean
  risk_control_enabled: boolean
  mode: ModerationMode
  worker_count: number
  max_workers: number
  active_workers: number
  idle_workers: number
  queue_size: number
  queue_length: number
  queue_usage_percent: number
  enqueued: number
  dropped: number
  processed: number
  errors: number
  pre_block_active: number
  pre_block_checked: number
  pre_block_allowed: number
  pre_block_blocked: number
  pre_block_errors: number
  pre_block_avg_latency_ms: number
  pre_block_api_key_active: number
  pre_block_api_key_available_count: number
  pre_block_api_key_total_calls: number
  pre_block_api_key_loads: ContentModerationAPIKeyLoad[]
  api_key_statuses: ContentModerationAPIKeyStatus[]
  flagged_hash_count: number
  local_audit?: ContentModerationLocalAuditStats
  last_cleanup_at?: string
  last_cleanup_deleted_hit: number
  last_cleanup_deleted_non_hit: number
}

export interface ContentModerationAPIKeyLoad {
  index: number
  key_hash: string
  masked: string
  status: ContentModerationAPIKeyStatusValue
  active: number
  total: number
  success: number
  errors: number
  avg_latency_ms: number
  last_latency_ms: number
  last_http_status: number
}

export interface ContentModerationLog {
  engine_meta?: ModerationEngineMeta | null
  id: number
  request_id: string
  user_id: number | null
  user_email: string
  api_key_id: number | null
  api_key_name: string
  group_id: number | null
  group_name: string
  endpoint: string
  provider: string
  model: string
  mode: string
  action: string
  flagged: boolean
  highest_category: string
  highest_score: number
  matched_keyword: string
  category_scores: Record<string, number>
  threshold_snapshot: Record<string, number>
  input_excerpt: string
  upstream_latency_ms: number | null
  error: string
  violation_count: number
  auto_banned: boolean
  email_sent: boolean
  user_status: string
  queue_delay_ms: number | null
  created_at: string
}

export type UpdateModerationEngineConfig = Pick<UpdateContentModerationConfig,
  'base_url' | 'model' | 'proxy_id' | 'api_keys' | 'api_keys_mode' | 'delete_api_key_hashes' |
  'clear_api_key' | 'timeout_ms' | 'retry_count' | 'thresholds'>

export interface ListContentModerationLogsParams {
  page?: number
  page_size?: number
  result?: string
  group_id?: number
  endpoint?: string
  search?: string
  from?: string
  to?: string
}

export interface ContentModerationLogsResponse {
  items: ContentModerationLog[]
  total: number
  page: number
  page_size: number
  pages: number
}

export interface ContentModerationUnbanUserResponse {
  user_id: number
  status: string
}

export interface DeleteFlaggedHashResponse {
  input_hash: string
  deleted: boolean
}

export interface ClearFlaggedHashesResponse {
  deleted: number
}

export async function getConfig(): Promise<ContentModerationConfig> {
  const { data } = await apiClient.get<ContentModerationConfig>('/admin/risk-control/config')
  return data
}

export async function searchAccounts(
  params: SearchContentModerationAccountsParams = {}
): Promise<ContentModerationExcludedAccount[]> {
  const query: Record<string, string | number | boolean> = {}
  if (params.search) query.search = params.search
  if (params.all_groups !== undefined) query.all_groups = params.all_groups
  if (params.group_ids && params.group_ids.length > 0) {
    query.group_ids = params.group_ids.join(',')
  }
  if (params.limit !== undefined) query.limit = params.limit
  const { data } = await apiClient.get<ContentModerationExcludedAccount[]>(
    '/admin/risk-control/accounts/search',
    { params: query }
  )
  return data
}

export async function updateConfig(
  payload: UpdateContentModerationConfig
): Promise<ContentModerationConfig> {
  const { data } = await apiClient.put<ContentModerationConfig>('/admin/risk-control/config', payload)
  return data
}

export async function getStatus(): Promise<ContentModerationRuntimeStatus> {
  const { data } = await apiClient.get<ContentModerationRuntimeStatus>('/admin/risk-control/status')
  return data
}

export async function testAPIKeys(
  payload: TestContentModerationAPIKeysPayload = {}
): Promise<TestContentModerationAPIKeysResponse> {
  const { data } = await apiClient.post<TestContentModerationAPIKeysResponse>('/admin/risk-control/api-keys/test', payload)
  return data
}

export async function listLogs(
  params: ListContentModerationLogsParams = {}
): Promise<ContentModerationLogsResponse> {
  const { data } = await apiClient.get<ContentModerationLogsResponse>('/admin/risk-control/logs', {
    params,
  })
  return data
}

export async function unbanUser(userID: number): Promise<ContentModerationUnbanUserResponse> {
  const { data } = await apiClient.post<ContentModerationUnbanUserResponse>(
    `/admin/risk-control/users/${userID}/unban`
  )
  return data
}

export async function deleteFlaggedHash(inputHash: string): Promise<DeleteFlaggedHashResponse> {
  const { data } = await apiClient.delete<DeleteFlaggedHashResponse>('/admin/risk-control/hashes', {
    data: { input_hash: inputHash },
  })
  return data
}

export async function clearFlaggedHashes(): Promise<ClearFlaggedHashesResponse> {
  const { data } = await apiClient.delete<ClearFlaggedHashesResponse>('/admin/risk-control/hashes/all')
  return data
}

export async function listLocalAudits(params: Record<string, unknown> = {}): Promise<{
  items: ContentModerationLocalAuditMetadata[]
  total: number
  page: number
  page_size: number
  pages: number
  metadata?: ContentModerationLocalAuditMetadata
}> {
  const { data } = await apiClient.get('/admin/risk-control/local-audits', { params })
  return data
}

export async function getLocalAudit(id: string): Promise<ContentModerationLocalAuditRecord> {
  const { data } = await apiClient.get<ContentModerationLocalAuditRecord>(`/admin/risk-control/local-audits/${id}`)
  return data
}

export async function downloadLocalAudit(id: string): Promise<Blob> {
  const { data } = await apiClient.get<Blob>(`/admin/risk-control/local-audits/${id}/download`, {
    responseType: 'blob',
  })
  return data
}

export async function deleteLocalAudit(id: string): Promise<void> {
  await apiClient.delete(`/admin/risk-control/local-audits/${id}`)
}

export const riskControlAPI = {
  getConfig,
  updateConfig,
  searchAccounts,
  getStatus,
  testAPIKeys,
  listLogs,
  unbanUser,
  deleteFlaggedHash,
  clearFlaggedHashes,
  listLocalAudits,
  getLocalAudit,
  downloadLocalAudit,
  deleteLocalAudit,
}

export default riskControlAPI
