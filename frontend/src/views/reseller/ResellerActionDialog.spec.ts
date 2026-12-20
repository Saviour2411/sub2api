import { describe, it, vi, expect, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import Dialog from './ResellerActionDialog.vue'
import History from './ResellerBalanceHistory.vue'
import { csvContent } from '@/api/reseller'

const { post, get } = vi.hoisted(() => ({ post: vi.fn(), get: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { post, get } }))
vi.mock('@/composables/useStepUp', () => ({
  useStepUp: () => ({ run: (fn: () => Promise<unknown>) => fn() }),
  isStepUpCancelled: () => false
}))
vi.mock('@/components/auth/TotpStepUpDialog.vue', () => ({ default: { template: '<div />' } }))
const stubs = { BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' } }
const row = { reseller_id: 33, user_id: 4, binding_id: 7, remaining: '3.50000000', email: 'demo@example.invalid' }

describe('代理资金操作', () => {
  beforeEach(() => {
    post.mockReset().mockResolvedValue({ data: {} })
    get.mockReset().mockResolvedValue({ data: { items: [], total: 0 } })
  })
  it('共享备注带原文和绑定编号，可清空且不提交资金操作备注', async () => {
    const member = { ...row, notes: '管理员填写' }
    const wrapper = mount(Dialog, { props: { mode: 'notes', agent: null, row: member }, global: { stubs } })
    await flushPromises()
    expect(wrapper.get('textarea').element.value).toBe(member.notes)
    await wrapper.get('textarea').setValue('')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(post.mock.calls[0][0]).toBe('/reseller/notes')
    expect(post.mock.calls[0][1]).toEqual({ user_id: 4, binding_id: 7, notes: '', previous_notes: member.notes })
    expect(wrapper.emitted('done')).toHaveLength(1)
  })
  it('余额记录以用户视角显示金额，按绑定查询并在筛选时回到首页', async () => {
    get.mockResolvedValue({ data: {
      balance: '10', total_recharged: '8', has_more: true,
      items: [{ kind: 'reseller_recover', amount: '-0.00000001', user_before: '10.00000001', user_after: '10', created_at: '2026-12-01T01:00:00Z' }]
    } })
    const wrapper = mount(History, { props: { agent: null, row }, global: { stubs } })
    await flushPromises()
    expect(get.mock.calls[0][0]).toBe('/reseller/balance-history')
    expect(get.mock.calls[0][1].params).toMatchObject({ user_id: 4, binding_id: 7, page: 1 })
    expect(wrapper.get('li').text()).toContain('-$0.00000001')
    expect(wrapper.get('li').text()).toContain('$10.00000001 → $10.00')
    await wrapper.findAll('button')[1].trigger('click')
    await flushPromises()
    expect(get.mock.calls[1][1].params.page).toBe(2)
    get.mockRejectedValueOnce(new Error('用户不在当前代理名下'))
    await wrapper.get('select').setValue('balance')
    await flushPromises()
    expect(get.mock.calls[2][1].params).toMatchObject({ kind: 'balance', page: 1 })
    expect(wrapper.get('[role="alert"]').text()).toContain('用户不在当前代理名下')
    expect(wrapper.find('li').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('$10.00')
    expect(post).not.toHaveBeenCalled()
  })
  it('预览后仅提交结算单号', async () => {
    post.mockResolvedValueOnce({ data: { id: 17, amount: '11.66666667', requests: 2 } })
    const wrapper = mount(Dialog, { props: { mode: 'preview', agent: 33, row }, global: { stubs } })
    await flushPromises()
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(wrapper.text()).toContain('11.66666667')
    expect(post.mock.calls[0][0]).toBe('/admin/resellers/33/preview')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(post.mock.calls[1][1]).toEqual({ settlement_id: 17 })
    expect(wrapper.emitted('done')).toHaveLength(1)
  })
  it('单独结算携带当前用户和绑定，确认时仅提交结算单号', async () => {
    post.mockResolvedValueOnce({ data: { id: 19, amount: '1.00000001', requests: 2, spend: '4', first_day: '2026-12-18', last_day: '2026-12-19' } })
    const wrapper = mount(Dialog, { props: { mode: 'member-preview', agent: 33, row: { ...row, pending: 1.00000001 } }, global: { stubs } })
    await flushPromises()
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(post.mock.calls[0][0]).toBe('/admin/resellers/33/member-preview')
    expect(post.mock.calls[0][1]).toEqual({ user_id: 4, binding_id: 7, cutoff: '' })
    expect(wrapper.text()).toContain('demo@example.invalid')
    expect(wrapper.text()).toContain('1.00000001')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(post.mock.calls[1][0]).toBe('/admin/resellers/33/member-settle')
    expect(post.mock.calls[1][1]).toEqual({ settlement_id: 19 })
  })
  it('回收复用相同幂等键并绑定当前归属', async () => {
    post.mockRejectedValueOnce(new Error('网络超时'))
    const wrapper = mount(Dialog, { props: { mode: 'balance', agent: null, row }, global: { stubs } })
    await flushPromises()
    await wrapper.find('select').setValue('-')
    await wrapper.find('input').setValue('1.25')
    for (let i=0;i<2;i++) {
      await wrapper.find('form').trigger('submit')
      await flushPromises()
    }
    expect(post.mock.calls[0][0]).toBe('/reseller/balance')
    expect(post.mock.calls[0][1]).toMatchObject({ amount: '-1.25', binding_id: 7, user_id: 4 })
    expect(post.mock.calls[0][2]).toEqual(post.mock.calls[1][2])
  })
  it('解绑展示金额并携带精确发放余额', async () => {
    const wrapper = mount(Dialog, { props: { mode: 'unbind', agent: 33, row }, global: { stubs } })
    await flushPromises()
    expect(wrapper.text()).toContain('3.50')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(post.mock.calls[0][1].targets[0].remaining).toBe('3.50000000')
  })
  it('一键跟随仅覆盖有全局成本且未配置的分组，零成本与独立价保留', async () => {
    const items = [
      { group_id: 1, group_name: '未配置', ceiling: 2, global_cost: null },
      { group_id: 2, group_name: '独立', ceiling: 2, global_cost: 1, cost: 0.8 },
      { group_id: 3, group_name: '可跟随', ceiling: 2, global_cost: 0 },
      { group_id: 4, group_name: '已有跟随', ceiling: 2, global_cost: 1, follows_global: true, cost: 1 }
    ]
    get.mockResolvedValue({ data: { items, total: items.length } })
    const wrapper = mount(Dialog, { props: { mode: 'configure', agent: 33, row }, global: { stubs } })
    await flushPromises()
    expect(wrapper.text()).not.toContain('默认成本')
    expect(wrapper.get('[aria-label="未配置 成本来源"] option[value="global"]').attributes('disabled')).toBeDefined()
    await wrapper.get('button').trigger('click')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(post.mock.calls[0][1]).toEqual({ share: '35', costs: { 2: '0.8' }, global_groups: [3, 4] })
  })
  it('全局调价限制上限，区分零成本和删除，并仅提交有改动的分组', async () => {
    const items = [
      { group_id: 1, group_name: '甲', ceiling: 2, global_cost: 1, followers: 3 },
      { group_id: 2, group_name: '乙', ceiling: 2, global_cost: 0 },
      { group_id: 3, group_name: '丙', ceiling: 2, global_cost: null },
      { group_id: 4, group_name: '丁', ceiling: 2, global_cost: 0.8 }
    ]
    get.mockResolvedValue({ data: { items, total: items.length } })
    post.mockResolvedValue({ data: { adjusted_rates: 7 } })
    const wrapper = mount(Dialog, { props: { mode: 'global-costs', agent: 0, row: {} }, global: { stubs } })
    await flushPromises()
    expect(wrapper.text()).toContain('3 位代理跟随')
    const field = wrapper.get('[aria-label="甲 成本倍率"]')
    await field.setValue('2.1')
    await wrapper.find('form').trigger('submit')
    expect(wrapper.get('[role=alert]').text()).toContain('0～2')
    expect(post).not.toHaveBeenCalled()
    await field.setValue('1.2334')
    await wrapper.get('[aria-label="乙 成本倍率"]').setValue('')
    await wrapper.get('[aria-label="丙 成本倍率"]').setValue('0')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(post.mock.calls[0][0]).toBe('/admin/resellers/0/global-costs')
    expect(post.mock.calls[0][1]).toEqual({ costs: { 1: '1.2334', 2: '', 3: '0' }, previous_costs: { 1: '1', 2: '0', 3: '' } })
    expect(wrapper.emitted('done')?.[0][0]).toContain('上调 7 条')
  })
  it('没有参与分组时禁止代理提交调价', async () => {
    const wrapper = mount(Dialog, { props: { mode: 'rate', agent: null, row }, global: { stubs } })
    await flushPromises()
    expect(wrapper.text()).toContain('没有可调整的余额分组')
    expect(wrapper.get('.btn-primary').attributes('disabled')).toBeDefined()
    await wrapper.find('form').trigger('submit')
    expect(post).not.toHaveBeenCalled()
  })
  it('没有默认成本也能绑定到启用的代理', async () => {
    get.mockResolvedValue({ data: { items: [{ reseller_id: 9, status: 'active' }], total: 1 } })
    const wrapper = mount(Dialog, { props: { mode: 'assign', agent: 0, row: { user_id: 4 } }, global: { stubs } })
    await flushPromises()
    await wrapper.get('select').setValue('9')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(post.mock.calls[0][0]).toBe('/admin/resellers/9/bind')
  })
  it('导出仅选中的列，转义公式和双引号', () => {
    const csv = csvContent([{ member: '=cmd"1', extra: '不显示' }], { member: '用户' })
    expect(csv).not.toContain('不显示')
    expect(csv).toContain("'=cmd\"\"1")
  })
})
