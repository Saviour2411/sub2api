import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import type { AdminUser } from '@/types'
import UserBalanceHistoryModal from '../UserBalanceHistoryModal.vue'

const mocks = vi.hoisted(() => ({ getUserBalanceHistory: vi.fn() }))
vi.mock('@/api/admin', () => ({ adminAPI: { users: mocks } }))
vi.mock('@/utils/format', () => ({ formatDateTime: () => 'date' }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
enableAutoUnmount(afterEach)
beforeEach(() => { vi.clearAllMocks(); vi.spyOn(console, 'error').mockImplementation(() => {}) })
afterEach(() => vi.restoreAllMocks())
function result(id: number) {
  return { items: [{ id, type: 'admin_balance', value: id, notes: `History ${id}` }], total: 1, total_recharged: id }
}
function deferred() {
  let resolve!: (value: ReturnType<typeof result>) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<ReturnType<typeof result>>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}
async function openDialog() {
  const wrapper = mount(UserBalanceHistoryModal, {
    props: { show: false, user: { id: 1, email: 'one@example.com', balance: 1 } as AdminUser },
    global: { stubs: { BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /></div>' }, Icon: true, Select: true } }
  })
  await wrapper.setProps({ show: true })
  return wrapper
}

describe('UserBalanceHistoryModal request ordering', () => {
  it('keeps the new user history when an old response finishes later', async () => {
    const old = deferred()
    mocks.getUserBalanceHistory.mockReturnValueOnce(old.promise).mockResolvedValueOnce(result(20))
    const wrapper = await openDialog()
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true, user: { id: 2, email: 'two@example.com', balance: 2 } as AdminUser })
    await flushPromises()
    old.resolve(result(10))
    await flushPromises()
    expect(wrapper.text()).toContain('History 20')
    expect(wrapper.text()).not.toContain('History 10')
    expect(wrapper.text()).toContain('$20.00')
  })

  it('does not end the current filter loading state when an old request finishes', async () => {
    const old = deferred()
    const current = deferred()
    mocks.getUserBalanceHistory.mockReturnValueOnce(old.promise).mockReturnValueOnce(current.promise)
    const wrapper = await openDialog()
    wrapper.findComponent({ name: 'Select' }).vm.$emit('change', 'balance')
    await flushPromises()
    old.resolve(result(10))
    await flushPromises()
    expect(wrapper.find('svg.animate-spin').exists()).toBe(true)
    expect(wrapper.text()).not.toContain('History 10')
    current.resolve(result(20))
    await flushPromises()
    expect(wrapper.find('svg.animate-spin').exists()).toBe(false)
    expect(wrapper.text()).toContain('History 20')
  })

  it.each(['close', 'unmount'])('ignores failures after %s', async (action) => {
    const pending = deferred()
    mocks.getUserBalanceHistory.mockReturnValueOnce(pending.promise)
    const wrapper = await openDialog()
    if (action === 'close') await wrapper.setProps({ show: false })
    else wrapper.unmount()
    pending.reject(new Error('Stale error'))
    await flushPromises()
    expect(console.error).not.toHaveBeenCalled()
  })

  it('still reports current failures and ends loading', async () => {
    const error = new Error('Current error')
    mocks.getUserBalanceHistory.mockRejectedValueOnce(error)
    const wrapper = await openDialog()
    await flushPromises()
    expect(console.error).toHaveBeenCalledWith('Failed to load balance history:', error)
    expect(wrapper.find('svg.animate-spin').exists()).toBe(false)
  })
})

describe('代理余额流水', () => {
  const grant = {
    id: 2, type: 'reseller_grant', value: 50, user_delta: '50', user_before: '0', user_after: '50',
    reseller_email: 'agent@example.invalid', notes: '首次发放', code: ''
  }
  const recover = {
    id: 3, type: 'reseller_recover', value: -0.00000001, user_delta: '-0.00000001',
    user_before: '50', user_after: '49.99999999', reseller_id: 12, notes: '回收测试', code: ''
  }
  const totals = { total_recharged: 5, total_reseller_granted: '50', total_reseller_recovered: '0.00000001' }

  it('按用户视角展示发放、回收和精确余额，支持跨来源相同编号', async () => {
    mocks.getUserBalanceHistory.mockResolvedValueOnce({
      ...totals, items: [grant, recover, ...result(2).items], total: 3
    })
    const wrapper = await openDialog()
    await flushPromises()
    expect(wrapper.text()).toContain('History 2')
    expect(wrapper.text()).toContain('agent@example.invalid')
    expect(wrapper.text()).toContain('#12')
    expect(wrapper.text()).toContain('首次发放')
    expect(wrapper.text()).toContain('回收测试')
    expect(wrapper.text()).toContain('$0.00 → $50.00')
    expect(wrapper.text()).toContain('$50.00 → $49.99999999')
    expect(wrapper.get('p.text-emerald-600').text()).toBe('+$50.00')
    expect(wrapper.get('p.text-red-600').text()).toBe('-$0.00000001')
    expect(wrapper.findAll('dd').map(el => el.text())).toEqual(['$5.00', '$50.00', '$0.00000001'])
    expect(wrapper.text()).not.toContain('...')
  })

  it.each(['reseller_grant', 'reseller_recover'])('切换到 %s 后重置分页并保留总额', async (type) => {
    mocks.getUserBalanceHistory.mockResolvedValueOnce({ ...totals, items: [grant, recover], total: 16 })
      .mockResolvedValueOnce({ ...totals, items: [recover], total: 16 })
      .mockResolvedValueOnce({ ...totals, items: [], total: 0 })
    const wrapper = await openDialog()
    await flushPromises()
    await wrapper.findAll('button').find(button => button.text() === 'pagination.next')!.trigger('click')
    await flushPromises()
    expect(mocks.getUserBalanceHistory).toHaveBeenLastCalledWith(1, 2, 15, undefined)
    const select = wrapper.findComponent({ name: 'Select' })
    select.vm.$emit('update:modelValue', type)
    select.vm.$emit('change', type)
    await flushPromises()
    expect(mocks.getUserBalanceHistory).toHaveBeenLastCalledWith(1, 1, 15, type)
    expect(wrapper.text()).toContain('admin.users.noBalanceHistory')
    expect(wrapper.findAll('dd').map(el => el.text())).toEqual(['$5.00', '$50.00', '$0.00000001'])
  })

  it('直接切换用户后请求失败时清除旧数据，可重试并兼容旧响应', async () => {
    mocks.getUserBalanceHistory.mockResolvedValueOnce({ ...totals, items: [grant], total: 1 })
      .mockRejectedValueOnce(new Error('加载失败')).mockResolvedValueOnce(result(3))
    const wrapper = await openDialog()
    await flushPromises()
    await wrapper.setProps({ user: { id: 2, email: 'other@example.invalid', balance: 0 } as AdminUser })
    await flushPromises()
    expect(wrapper.text()).not.toContain('agent@example.invalid')
    expect(wrapper.text()).not.toContain('$50.00')
    await wrapper.get('[role="alert"] button').trigger('click')
    await flushPromises()
    expect(mocks.getUserBalanceHistory).toHaveBeenLastCalledWith(2, 1, 15, undefined)
    expect(wrapper.text()).toContain('History 3')
    expect(wrapper.text()).not.toContain('admin.users.totalResellerGranted')
  })
})
