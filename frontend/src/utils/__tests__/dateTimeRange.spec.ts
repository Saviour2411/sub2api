import { describe, expect, it } from 'vitest'
import { formatLocalDateTime, getLast24HoursRange, parseRangeBoundary, toDateTimeInput, toRangeISO } from '../dateTimeRange'

describe('秒级时间范围', () => {
  it('近24小时冻结到秒且始终相差24小时', () => {
    const now = new Date(2026, 10, 28, 10, 15, 20, 987)
    const range = getLast24HoursRange(now)
    expect(range.end).toBe('2026-11-28T10:15:20')
    expect(parseRangeBoundary(range.end)!.getTime() - parseRangeBoundary(range.start)!.getTime()).toBe(86400000)
  })

  it('旧结束日期转为次日零点，精确结束时间不增加一天', () => {
    expect(toDateTimeInput('2026-11-28', true)).toBe('2026-11-29T00:00:00')
    expect(toDateTimeInput('2026-11-28T10:15:20', true)).toBe('2026-11-28T10:15:20')
    expect(toDateTimeInput('2026-11-28T10:15')).toBe('2026-11-28T10:15:00')
    expect(toDateTimeInput('2026-11-28T10:15:20.000')).toBe('2026-11-28T10:15:20')
  })

  it('与错误记录接口共用同一排他上界', () => {
    const end = new Date(2026, 10, 28, 10, 15, 20)
    expect(toRangeISO(formatLocalDateTime(end), true)).toBe(end.toISOString())
    expect(toRangeISO('2026-11-28', true)).toBe(new Date(2026, 10, 29).toISOString())
    expect(toRangeISO('2026-11-28T10:15:20+08:00')).toBe('2026-11-28T02:15:20.000Z')
  })

  it.each(['', 'bad', '2026-02-30', '2026-11-28T25:00:00', '2026-11-28T10:00:60', '2026-02-30T10:00:00Z', '2026-11-28T10:00:00.123Z', '2026-11-28T10:00:00.123'])('拒绝无效或非秒精度输入 %s', value => {
    expect(parseRangeBoundary(value)).toBeNull()
    expect(toDateTimeInput(value)).toBe('')
  })
})
