const dateOnlyPattern = /^\d{4}-\d{2}-\d{2}$/
const localDateTimePattern = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(?::\d{2})?$/

export const isDateOnly = (value: string): boolean => dateOnlyPattern.test(value)

export function formatLocalDateTime(date: Date): string {
  const pad = (value: number) => String(value).padStart(2, '0')
  return `${String(date.getFullYear()).padStart(4, '0')}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
}

// 日期结束值包含当天，日期时间结束值不包含该时刻，统一转换成排他上界。
export function parseRangeBoundary(value: string, end = false): Date | null {
  const raw = value.trim().replace(/(T\d{2}:\d{2}:\d{2})\.0+$/, '$1')
  const dateOnly = isDateOnly(raw)
  const local = dateOnly ? `${raw}T00:00:00` : raw
  if (!localDateTimePattern.test(local) && !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.000)?(?:Z|[+-]\d{2}:\d{2})$/.test(local)) return null
  const date = new Date(local)
  if (!Number.isFinite(date.getTime())) return null
  if (!localDateTimePattern.test(local)) {
    const wallTime = new Date(`${local.slice(0, 19)}Z`)
    if (!Number.isFinite(wallTime.getTime()) || wallTime.toISOString().slice(0, 19) !== local.slice(0, 19)) return null
  }
  if (localDateTimePattern.test(local)) {
    const normalized = local.length === 16 ? `${local}:00` : local
    if (formatLocalDateTime(date) !== normalized) return null
  }
  if (dateOnly && end) date.setDate(date.getDate() + 1)
  return date
}

export function toDateTimeInput(value: string, end = false): string {
  const date = parseRangeBoundary(value, end)
  return date ? formatLocalDateTime(date) : ''
}

export function toRangeISO(value: string | undefined, end = false): string | undefined {
  return value ? parseRangeBoundary(value, end)?.toISOString() : undefined
}

export function getTodayRange(now = new Date()): { start: string; end: string } {
  const start = new Date(now.getTime())
  start.setHours(0, 0, 0, 0)
  const end = new Date(start.getTime())
  end.setDate(end.getDate() + 1)
  return { start: formatLocalDateTime(start), end: formatLocalDateTime(end) }
}

export function getLast24HoursRange(now = new Date()): { start: string; end: string } {
  const end = new Date(Math.floor(now.getTime() / 1000) * 1000)
  return { start: formatLocalDateTime(new Date(end.getTime() - 86400000)), end: formatLocalDateTime(end) }
}
