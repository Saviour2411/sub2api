import { describe, it, vi, expect, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import Dialog from './ResellerActionDialog.vue'
import { csvContent } from '@/api/reseller'

const { post, get } = vi.hoisted(() => ({ post: vi.fn(), get: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { post, get } }))
vi.mock('@/composables/useStepUp', () => ({
  useStepUp: () => ({ run: (fn: () => Promise<unknown>) => fn() }),
  isStepUpCancelled: () => false
}))
vi.mock('@/components/auth/TotpStepUpDialog.vue', () => ({ default: { template: '<div />' } }))
const stubs = { BaseDialog: { template: '<div><slot /></div>' } }
const row = { reseller_id: 33, user_id: 4, binding_id: 7, remaining: '3.50000000', email: 'demo@example.invalid' }

describe('代理资金操作', () => {
  beforeEach(() => {
    post.mockReset().mockResolvedValue({ data: {} })
    get.mockReset().mockResolvedValue({ data: { items: [], total: 0 } })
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
  it('导出仅选中的列，转义公式和双引号', () => {
    const csv = csvContent([{ member: '=cmd"1', extra: '不显示' }], { member: '用户' })
    expect(csv).not.toContain('不显示')
    expect(csv).toContain("'=cmd\"\"1")
  })
})
