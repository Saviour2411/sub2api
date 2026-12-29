import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createPinia } from 'pinia'
import { defineComponent, h, ref } from 'vue'
import HeaderOverrideEditor from '../HeaderOverrideEditor.vue'
import type { HeaderOverrideRow } from '../credentialsBuilder'

const i18n = createI18n({ legacy: false, locale: 'en', missingWarn: false, fallbackWarn: false, messages: { en: {} } })

function mountEditor(initial: HeaderOverrideRow[], allowVariables = true) {
  const rows = ref<HeaderOverrideRow[]>(initial)
  const Host = defineComponent({
    setup: () => () =>
      h(HeaderOverrideEditor, {
        rows: rows.value,
        allowVariables,
        'onUpdate:rows': (next: HeaderOverrideRow[]) => {
          rows.value = next
        }
      })
  })
  const wrapper = mount(Host, { attachTo: document.body, global: { plugins: [i18n, createPinia()] } })
  return { wrapper, rows }
}

describe('HeaderOverrideEditor', () => {
  it('adds a suggested row when no value input is being edited', async () => {
    const { wrapper, rows } = mountEditor([])
    await wrapper.get('[data-testid="header-override-variable-user_id"]').trigger('click')
    expect(rows.value).toEqual([{ name: 'x-gateway-user-id', value: '{{user_id}}', mode: 'replace' }])

    // 连点同一个变量会按追加动作保留第二个值
    await wrapper.get('[data-testid="header-override-variable-user_id"]').trigger('click')
    expect(rows.value).toEqual([
      { name: 'x-gateway-user-id', value: '{{user_id}}', mode: 'replace' },
      { name: 'x-gateway-user-id', value: '{{user_id}}', mode: 'append' }
    ])
    wrapper.unmount()
  })

  it('建议的头名已有静态值时，追加变量', async () => {
    const { wrapper, rows } = mountEditor([{ name: 'X-Gateway-User-Id', value: 'fixed' }])
    await wrapper.get('[data-testid="header-override-variable-user_id"]').trigger('click')
    expect(rows.value).toEqual([
      { name: 'X-Gateway-User-Id', value: 'fixed' },
      { name: 'x-gateway-user-id', value: '{{user_id}}', mode: 'append' }
    ])
    wrapper.unmount()
  })

  it('首行可切换动作，后续同名行禁用覆盖，协议头禁用追加', async () => {
    const { wrapper, rows } = mountEditor([
      { name: 'X-Trace', value: 'a', mode: 'replace' },
      { name: 'x-trace', value: 'b', mode: 'append' },
      { name: 'User-Agent', value: 'ua', mode: 'replace' }
    ])
    const modes = wrapper.findAll('[data-testid="header-override-mode"]')
    await modes[0].setValue('append')
    expect(rows.value[0].mode).toBe('append')
    expect(modes[1].get('option[value="replace"]').attributes('disabled')).toBeDefined()
    expect(modes[2].get('option[value="append"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it('空名称行在光标位置插入同名变量时自动使用追加', async () => {
    const { wrapper, rows } = mountEditor([
      { name: 'x-gateway-user-id', value: 'fixed', mode: 'replace' },
      { name: '', value: '', mode: 'replace' }
    ])
    const input = wrapper.findAll('[data-testid="header-override-value"]')[1].element as HTMLInputElement
    input.focus()
    await wrapper.get('[data-testid="header-override-variable-user_id"]').trigger('click')
    expect(rows.value[1]).toEqual({ name: 'x-gateway-user-id', value: '{{user_id}}', mode: 'append' })
    wrapper.unmount()
  })

  it('inserts at the caret of the value input being edited', async () => {
    const { wrapper, rows } = mountEditor([{ name: 'x-trace', value: 'u=;end' }])
    const input = wrapper.get('[data-testid="header-override-value"]').element as HTMLInputElement
    input.focus()
    input.setSelectionRange(2, 2)
    await wrapper.get('[data-testid="header-override-variable-request_id"]').trigger('click')
    expect(rows.value).toEqual([{ name: 'x-trace', value: 'u={{request_id}};end' }])
    wrapper.unmount()
  })

  it('shows a preview for valid variables and an inline error for unknown ones', async () => {
    const { wrapper } = mountEditor([
      { name: 'x-user', value: 'id-{{user_id}}' },
      { name: 'x-bad', value: '{{nope}}' }
    ])
    const previews = wrapper.findAll('[data-testid="header-override-row-preview"]')
    expect(previews).toHaveLength(1)
    expect(previews[0].text()).toContain('x-user: id-10086')
    expect(wrapper.findAll('[data-testid="header-override-row-error"]')).toHaveLength(1)
    wrapper.unmount()
  })

  it('hides the variable picker and flags variables when the account cannot report identity', () => {
    const { wrapper } = mountEditor([{ name: 'x-user', value: '{{user_id}}' }], false)
    expect(wrapper.find('[data-testid="header-override-variables"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="header-override-variables-unavailable"]').exists()).toBe(true)
    expect(wrapper.findAll('[data-testid="header-override-row-error"]')).toHaveLength(1)
    wrapper.unmount()
  })
})
