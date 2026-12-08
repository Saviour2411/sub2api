import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import PlatformUsageBreakdown from '../PlatformUsageBreakdown.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

describe('PlatformUsageBreakdown touch controls', () => {
  let wrapper: ReturnType<typeof mount>
  afterEach(() => {
    wrapper?.unmount()
    document.body.innerHTML = ''
  })

  it('opens details by tapping and dismisses them with another tap, Escape or blur', async () => {
    wrapper = mount(PlatformUsageBreakdown, {
      attachTo: document.body,
      props: { today: 1, total: 2, byPlatform: [{ platform: 'openai', today_actual_cost: 1, total_actual_cost: 2 }] }
    })
    const trigger = wrapper.get('button')
    expect(trigger.attributes('aria-expanded')).toBe('false')
    await trigger.trigger('click')
    expect(trigger.attributes('aria-expanded')).toBe('true')
    const tooltip = document.getElementById(trigger.attributes('aria-controls'))
    expect(tooltip?.textContent).toContain('OpenAI')
    expect(tooltip?.style.display).not.toBe('none')
    await trigger.trigger('click')
    expect(trigger.attributes('aria-expanded')).toBe('false')
    await trigger.trigger('click')
    await trigger.trigger('keydown', { key: 'Escape' })
    expect(trigger.attributes('aria-expanded')).toBe('false')
    await trigger.trigger('click')
    await trigger.trigger('blur')
    expect(trigger.attributes('aria-expanded')).toBe('false')
  })

  it('does not show a details control for zero usage', () => {
    wrapper = mount(PlatformUsageBreakdown, { props: { today: 0, total: 0 } })
    expect(wrapper.find('button').exists()).toBe(false)
  })
})
