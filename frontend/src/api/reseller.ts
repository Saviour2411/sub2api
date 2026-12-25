import { apiClient } from './client'

export interface ReportRow {
  [key: string]: string | number | boolean | null | undefined
  id?: number
  operation_id?: number
  settlement_id?: number
  status?: string
  message?: string
  user_id?: number
  reseller_id?: number
  binding_id?: number
  group_id?: number
  email?: string
  notes?: string
  member?: string
  day?: string
  remaining?: string
  signup_code?: string | null
}
export interface Report { items: ReportRow[]; total: number }
export interface MemberHistory {
  balance: string
  total_recharged: string
  has_more: boolean
  items: {
    kind: string
    created_at: string
    amount: string
    user_before: string | null
    user_after: string | null
  }[]
}
export type ReportParams = Record<string, string | number | undefined | number[]>
export type Resource = 'agents' | 'totals' | 'overview' | 'members' | 'rates' | 'groups' | 'candidates' |
  'usage' | 'stats' | 'funds' | 'settlements' | 'items' | 'audit'
export type Operation = 'configure' | 'global-costs' | 'bind' | 'transfer' | 'unbind' | 'allocate' | 'balance' | 'notes' | 'rate' | 'preview' | 'settle' | 'member-preview' | 'member-settle'
export function resellerAPI(agent: number | null) {
  const prefix = agent === null ? '/reseller' : '/admin/resellers/' + agent
  const report = async (resource: Resource, params: ReportParams = {}) =>
    (await apiClient.get<Report>(prefix + '/' + resource, { params, paramsSerializer: { indexes: null } })).data
  const settlementStatus = async (operationID = 0) =>
    (await apiClient.get<ReportRow>(prefix + '/settlement-status', { params: { operation_id: operationID } })).data
  const balanceHistory = async (member: ReportRow, kind: string, page: number) =>
    (await apiClient.get<MemberHistory>(prefix + '/balance-history', {
      params: { user_id: member.user_id, binding_id: member.binding_id, kind, page, page_size: 10 }
    })).data
  async function all(resource: Resource, params: ReportParams = {}) {
    const rows: ReportRow[] = []
    for (let page = 1; ; page++) {
      const batch = await report(resource, { ...params, page, page_size: 500 })
      rows.push(...batch.items)
      if (!batch.items.length || rows.length >= batch.total) return rows
    }
  }
  async function change(operation: Operation, body: object, key: string) {
    return (await apiClient.post<ReportRow>(prefix + '/' + operation, body, {
      headers: { 'Idempotency-Key': key }
    })).data
  }
  return { report, all, change, balanceHistory, settlementStatus }
}

export function beijingDate(offset = 0) {
  return new Date(Date.now() + (8 + offset * 24) * 3600000).toISOString().slice(0, 10)
}

export function usd(value: unknown) {
  const n = Number(value ?? 0)
  return n.toLocaleString('en-US', { style: 'currency', currency: 'USD', minimumFractionDigits: 2, maximumFractionDigits: 8 })
}

export function csvContent(rows: ReportRow[], columns: Record<string, string>) {
  const cell = (value: unknown) => {
    let text = String(value ?? '')
    if (typeof value === 'string' && /^[\s]*[=+@-]/.test(text)) text = "'" + text
    return '"' + text.replace(/"/g, '""') + '"'
  }
  return '\ufeff' + [Object.values(columns), ...rows.map(row => Object.keys(columns).map(key => row[key]))]
    .map(row => row.map(cell).join(',')).join('\r\n')
}
