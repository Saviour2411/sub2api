import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import Pagination from '../Pagination.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
enableAutoUnmount(afterEach)

function mountPagination() {
  return mount(Pagination, {
    props: { total: 200, page: 1, pageSize: 20, showJump: true, showPageSizeSelector: false },
    global: { stubs: { Icon: true } }
  })
}

describe('pagination jump input', () => {
  it('总数未知时可直接跳过尚未访问的页面', async () => {
    const wrapper = mount(Pagination, { props: { total: 21, page: 1, pageSize: 20, showJump: true, totalKnown: false, hasMore: true }, global: { stubs: { Icon: true } } })
    expect(wrapper.get('input').attributes('max')).toBeUndefined()
    await wrapper.get('input').setValue('1000')
    await wrapper.get('.btn').trigger('click')
    expect(wrapper.emitted('update:page')).toEqual([[1000]])
    expect(wrapper.text()).toContain('pagination.totalUnknown')
  })

  it.each(['0', '-1', '2.5', '9007199254740991'])('拒绝非法或溢出页码 %s', async value => {
    const wrapper = mountPagination()
    await wrapper.get('input').setValue(value)
    await wrapper.get('.btn').trigger('click')
    expect(wrapper.emitted('update:page')).toBeUndefined()
    expect(wrapper.find('[role="alert"]').exists()).toBe(true)
  })

  it('计数只响应明确的统计操作，加载时禁止重复跳页', async () => {
    const wrapper = mount(Pagination, { props: { total: 21, page: 1, pageSize: 20, totalKnown: false, showCount: true, showJump: true, loading: true }, global: { stubs: { Icon: true } } })
    expect(wrapper.emitted('request:total')).toBeUndefined()
    expect(wrapper.get('input').attributes('disabled')).toBeDefined()
    await wrapper.setProps({ loading: false })
    await wrapper.findAll('button').find(b => b.text().includes('pagination.countTotal'))!.trigger('click')
    expect(wrapper.emitted('request:total')).toHaveLength(1)
  })
  it.each(['click', 'enter'])('jumps to the entered numeric page using %s', async (action) => {
    const wrapper = mountPagination()
    const input = wrapper.get('input[type="number"]')
    await input.setValue('3')
    if (action === 'click') await wrapper.get('.btn').trigger('click')
    else await input.trigger('keyup', { key: 'Enter' })
    expect(wrapper.emitted('update:page')).toEqual([[3]])
    expect((input.element as HTMLInputElement).value).toBe('')
  })

  it('clamps an entered page to the last page', async () => {
    const wrapper = mountPagination()
    await wrapper.get('input').setValue('99')
    await wrapper.get('.btn').trigger('click')
    expect(wrapper.emitted('update:page')).toEqual([[10]])
  })

  it('ignores an empty jump input', async () => {
    const wrapper = mountPagination()
    await wrapper.get('.btn').trigger('click')
    expect(wrapper.emitted('update:page')).toBeUndefined()
  })
})
