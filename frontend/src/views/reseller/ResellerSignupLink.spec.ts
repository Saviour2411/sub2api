import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ResellerSignupLink from './ResellerSignupLink.vue'

const { copy, detail } = vi.hoisted(() => ({ copy: vi.fn(), detail: vi.fn() }))
vi.mock('@/api/user', () => ({ default: { getAffiliateDetail: detail } }))
vi.mock('@/composables/useClipboard', async () => {
  const { ref } = await import('vue')
  return { useClipboard: () => ({ copyToClipboard: copy, copied: ref(false) }) }
})

describe('代理专属注册链接', () => {
  beforeEach(() => { vi.resetAllMocks() })

  it('默认只绑定代理，勾选返利后复制包含两个参数的链接', async () => {
    const wrapper = mount(ResellerSignupLink, { props: { code: 'ABC123', affiliateEnabled: true } })
    const url = window.location.origin + '/register?agent=ABC123'
    expect(wrapper.get('code').text()).toBe(url)
    expect(detail).not.toHaveBeenCalled()
    await wrapper.get('input').setValue(true)
    await wrapper.get('button').trigger('click')
    expect(copy).toHaveBeenCalledWith(url + '&aff=ABC123', '注册链接已复制')
    await wrapper.setProps({ affiliateEnabled: false })
    expect(wrapper.find('input').exists()).toBe(false)
    expect(wrapper.get('code').text()).toBe(url)
  })

  it('无历史邀请码的账号可在关闭返利时初始化并重试', async () => {
    detail.mockRejectedValueOnce(new Error('加载失败')).mockResolvedValueOnce({ aff_code: 'NEW012' })
    const wrapper = mount(ResellerSignupLink, { props: { code: null, affiliateEnabled: false } })
    await flushPromises()
    expect(wrapper.find('code').exists()).toBe(false)
    await wrapper.get('[role="alert"] button').trigger('click')
    await flushPromises()
    expect(wrapper.get('code').text()).toBe(window.location.origin + '/register?agent=NEW012')
    expect(detail).toHaveBeenCalledTimes(2)
  })
})
