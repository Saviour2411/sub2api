import { DOMWrapper, enableAutoUnmount, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import DateRangePicker from '../DateRangePicker.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key, locale: ref('zh') }) }))
enableAutoUnmount(afterEach)
const page = () => new DOMWrapper(document.body)
beforeEach(() => { vi.useFakeTimers(); vi.setSystemTime(new Date(2026, 10, 28, 12, 34, 56)) })
afterEach(() => { document.body.replaceChildren(); vi.useRealTimers() })

async function openPicker() {
  const wrapper = mount(DateRangePicker, {
    props: { withTime: true, startDate: '2026-11-28T10:15:20', endDate: '2026-11-28T12:30:40' },
    global: { stubs: { Icon: true } },
  })
  await wrapper.get('.date-picker-trigger').trigger('click')
  return wrapper
}

describe('秒级日期控件', () => {
  it.each([
    { withTime: false, startDate: '2026-11-28', endDate: '2026-11-28' },
    { withTime: true, startDate: '2026-11-28T00:00:00', endDate: '2026-11-29T00:00:00' },
  ])('初始化整日范围时默认选中今天：$withTime', async (props) => {
    const wrapper = mount(DateRangePicker, { props, global: { stubs: { Icon: true } } })
    await wrapper.vm.$nextTick()
    expect(wrapper.get('.date-picker-trigger').text()).toBe('dates.today')
    await wrapper.get('.date-picker-trigger').trigger('click')
    expect(page().get('.date-picker-preset-active').text()).toBe('dates.today')
    await page().get('.date-picker-apply').trigger('click')
    expect(wrapper.emitted('change')?.[0]?.[0]).toEqual({
      startDate: props.startDate, endDate: props.endDate, preset: 'today',
    })
  })

  it('输入与显示完整秒数并且只在应用时提交', async () => {
    const wrapper = await openPicker()
    const inputs = page().findAll('input[type="datetime-local"]')
    expect(inputs).toHaveLength(2)
    expect(inputs[0].attributes('step')).toBe('1')
    await inputs[0].setValue('2026-11-28T10:15:21')
    await inputs[1].setValue('2026-11-28T10:15:22')
    expect(wrapper.emitted('change')).toBeUndefined()
    await page().get('.date-picker-apply').trigger('click')
    expect(wrapper.emitted('change')?.[0]?.[0]).toEqual({ startDate: '2026-11-28T10:15:21', endDate: '2026-11-28T10:15:22', preset: null })
  })

  it('近24小时保留时分秒，关闭与重新打开不移动已应用范围', async () => {
    const wrapper = await openPicker()
    await page().findAll('.date-picker-preset').find(b => b.text() === 'dates.last24Hours')!.trigger('click')
    await page().get('.date-picker-apply').trigger('click')
    expect(wrapper.emitted('change')?.[0]?.[0]).toEqual({ startDate: '2026-11-27T12:34:56', endDate: '2026-11-28T12:34:56', preset: 'last24Hours' })
    await wrapper.setProps({ startDate: '2026-11-27T12:34:56', endDate: '2026-11-28T12:34:56' })
    vi.advanceTimersByTime(5000)
    await wrapper.get('.date-picker-trigger').trigger('click')
    expect(new Date(page().findAll<HTMLInputElement>('input')[1].element.value)).toEqual(new Date(2026, 10, 28, 12, 34, 56))
  })

  it('整日预设结束于次日零点', async () => {
    const wrapper = await openPicker()
    await page().findAll('.date-picker-preset').find(b => b.text() === 'dates.yesterday')!.trigger('click')
    await page().get('.date-picker-apply').trigger('click')
    expect(wrapper.emitted('change')?.[0]?.[0]).toMatchObject({ startDate: '2026-11-27T00:00:00', endDate: '2026-11-28T00:00:00' })
  })

  it.each(['2026-11-28T10:15:20', '2026-11-28T10:15:19', ''])('拒绝零长度、倒序和空范围 %s', async end => {
    const wrapper = await openPicker()
    await page().findAll('input')[1].setValue(end)
    expect(page().get('.date-picker-apply').attributes('disabled')).toBeDefined()
    await page().get('.date-picker-apply').trigger('click')
    expect(wrapper.emitted('change')).toBeUndefined()
  })

  it('旧日期参数在时间模式下保持整日范围', async () => {
    const wrapper = await openPicker()
    await wrapper.setProps({ startDate: '2026-11-27', endDate: '2026-11-28' })
    await page().get('.date-picker-apply').trigger('click')
    expect(wrapper.emitted('change')?.[0]?.[0]).toMatchObject({ startDate: '2026-11-27T00:00:00', endDate: '2026-11-29T00:00:00' })
  })
})
