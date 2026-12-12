import { mount, flushPromises } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ModelQualitySettings from '../ModelQualitySettings.vue'
const mocks = vi.hoisted(() => ({
  config: vi.fn(),
  save: vi.fn(),
  keys: vi.fn(),
  groups: vi.fn(),
  runNow: vi.fn(),
  all: vi.fn()
}))
vi.mock('@/api/modelQuality', async (original) => ({
  ...(await original<typeof import('@/api/modelQuality')>()),
  modelQualityAPI: mocks
}))
vi.mock('@/api/admin/groups', () => ({
  groupsAPI: {
    getAll: mocks.all,
    getModelAllowlistCandidates: vi.fn().mockResolvedValue(['model-a'])
  }
}))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ fetchPublicSettings: vi.fn(), showSuccess: vi.fn() })
}))
let wrapper: ReturnType<typeof mount> | undefined
const call = (group_id: number) => ({
  group_id,
  key_id: 1,
  protocol: 'responses',
  model: 'model-a',
  max_output_tokens: 8192,
  timeout_seconds: 600
})
beforeEach(() => {
  vi.clearAllMocks()
  mocks.all.mockResolvedValue([
    { id: 7, name: '国产模型组', platform: 'openai', status: 'active' },
    { id: 8, name: 'Claude 组', platform: 'anthropic', status: 'active' }
  ])
  mocks.config.mockResolvedValue({
    schema_version: 2,
    enabled: false,
    version: 1,
    initialization_required: true,
    endpoint: 'https://api.example.net/v1',
    questions: [
      {
        id: 'art',
        name: '动画题',
        prompt: '生成动画',
        output_type: 'svg',
        rule: {
          kind: 'model',
          judge_prompt: '判断',
          judge: { ...call(8), protocol: 'messages', model: 'judge-model' }
        }
      }
    ],
    groups: [
      {
        group_id: 7,
        interval_minutes: 60,
        targets: [{ ...call(7), id: 'target-a', question_ids: ['art'] }]
      }
    ]
  })
  mocks.keys.mockResolvedValue([{ id: 1, name: '测试密钥', masked_key: 'sk-****abcd' }])
  mocks.groups.mockResolvedValue([])
  mocks.save.mockImplementation((config) => Promise.resolve(config))
})
afterEach(() => wrapper?.unmount())
describe('多平台自定义降智检测设置', () => {
  it('新增模型采用128000输出上限和1200秒超时', async () => {
    wrapper = mount(ModelQualitySettings)
    await flushPromises()
    const add = wrapper.findAll('button').find((button) => button.text() === '添加模型')!
    await add.trigger('click')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(mocks.save.mock.lastCall?.[0].groups[0].targets[1]).toMatchObject({
      max_output_tokens: 128000,
      timeout_seconds: 1200
    })
    expect(mocks.save.mock.lastCall?.[0].groups[0].targets[0]).toMatchObject({
      max_output_tokens: 8192,
      timeout_seconds: 600
    })
  })
  it('默认沿用待测模型，不重新启用旧版已停用的判题密钥', async () => {
    wrapper = mount(ModelQualitySettings)
    await flushPromises()
    expect(mocks.all).toHaveBeenCalledWith()
    expect(mocks.keys).toHaveBeenCalledWith(7)
    expect(mocks.keys).not.toHaveBeenCalledWith(8)
    expect(wrapper.findAllComponents({ name: 'QualityCallFields' })).toHaveLength(1)
    expect(wrapper.text()).toContain('sk-****abcd')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(mocks.save).toHaveBeenCalledWith(
      expect.objectContaining({
        questions: [
          expect.objectContaining({
            rule: { kind: 'model', judge_prompt: '判断' }
          })
        ],
        groups: [
          expect.objectContaining({
            targets: [expect.objectContaining({ group_id: 7, protocol: 'responses' })]
          })
        ]
      })
    )
  })
  it('跨分组统一判题，题目复制完整默认值后可独立修改并还原', async () => {
    wrapper = mount(ModelQualitySettings)
    await flushPromises()
    await wrapper.get('.quality-settings-tabs button:last-child').trigger('click')
    await wrapper.get('[aria-label="所有分组共用判题模型"]').trigger('click')
    const shared = wrapper.get('section[aria-label="默认判题模型"]')
    const selects = shared.findAll('select')
    await selects[0].setValue('8')
    await flushPromises()
    expect(mocks.keys).toHaveBeenCalledWith(8)
    await selects[1].setValue('messages')
    await selects[2].setValue('1')
    await shared.get('input[placeholder="模型 ID"]').setValue('shared-model')
    await shared.get('input[maxlength="32"]').setValue('low')
    await shared.get('input[min="1"]').setValue('2048')
    await shared.get('input[min="30"]').setValue('120')
    await shared.get('textarea').setValue('{"temperature":0.1}')
    await wrapper.get('.quality-settings-tabs button:nth-child(2)').trigger('click')
    const question = wrapper.get('section[aria-label="本题判题模型"]')
    expect(question.text()).toContain('Claude 组 · shared-model · messages')
    const toggle = question.get('[role="switch"]')
    await toggle.trigger('click')
    await flushPromises()
    await question.get('input[placeholder="模型 ID"]').setValue('svg-model')
    await question.get('input[min="30"]').setValue('90')
    await question.get('textarea').setValue('{"temperature":0.2}')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    const saved = mocks.save.mock.lastCall?.[0]
    expect(saved.default_judge).toMatchObject({
      group_id: 8,
      model: 'shared-model',
      protocol: 'messages',
      key_id: 1,
      reasoning_effort: 'low',
      max_output_tokens: 2048,
      timeout_seconds: 120,
      extra_body: { temperature: 0.1 }
    })
    expect(saved.questions[0].judge_override).toEqual({
      ...saved.default_judge,
      model: 'svg-model',
      timeout_seconds: 90,
      extra_body: { temperature: 0.2 }
    })
    expect(saved.groups[0].targets[0]).toMatchObject(call(7))
    await question.findAll('select')[0].setValue('7')
    await flushPromises()
    expect(saved.questions[0].judge_override.key_id).toBeNull()
    expect(saved.default_judge.key_id).toBe(1)
    await toggle.trigger('click')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(mocks.save.mock.lastCall?.[0].questions[0].judge_override).toBeUndefined()
    expect(question.text()).toContain('shared-model')
  })
  it('已保存的专属判题设置可加载，切换本地比较后不保留密钥和无效参数状态', async () => {
    const settings = await mocks.config()
    settings.default_judge = call(7)
    settings.questions[0].judge_override = { ...call(8), model: '专属' }
    wrapper = mount(ModelQualitySettings)
    await flushPromises()
    const question = wrapper.get('section[aria-label="本题判题模型"]')
    expect(question.get('input[placeholder="模型 ID"]').element).toHaveProperty('value', '专属')
    await question.get('textarea').setValue('{bad')
    await wrapper.get('form').trigger('submit')
    expect(mocks.save).not.toHaveBeenCalled()
    await wrapper.get('.quality-question-fields label:last-child select').setValue('number')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(mocks.save.mock.lastCall?.[0].questions[0].judge_override).toBeUndefined()
    expect(mocks.save.mock.lastCall?.[0].default_judge).toEqual(call(7))
  })
  it('默认判题的无效扩展参数阻止保存，关闭统一判题后恢复', async () => {
    wrapper = mount(ModelQualitySettings)
    await flushPromises()
    const toggle = wrapper.get('[aria-label="所有分组共用判题模型"]')
    await toggle.trigger('click')
    await wrapper.get('section[aria-label="默认判题模型"] textarea').setValue('[]')
    await wrapper.get('form').trigger('submit')
    expect(mocks.save).not.toHaveBeenCalled()
    await toggle.trigger('click')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(mocks.save.mock.lastCall?.[0].default_judge).toBeUndefined()
    expect(wrapper.text()).toContain('由各待测模型自行判题')
  })
  it('无效扩展JSON阻止保存，修正后可以保存', async () => {
    wrapper = mount(ModelQualitySettings)
    await flushPromises()
    const extra = wrapper.findAll('.quality-extra textarea')[0]
    await extra.setValue('{bad')
    await wrapper.get('form').trigger('submit')
    expect(mocks.save).not.toHaveBeenCalled()
    await extra.setValue('{"temperature":0}')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(mocks.save).toHaveBeenCalledTimes(1)
  })
  it('删除题目同步清除模型绑定，草稿允许保存', async () => {
    wrapper = mount(ModelQualitySettings)
    await flushPromises()
    await wrapper.get('[aria-label="删除题目"]').trigger('click')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(mocks.save).toHaveBeenCalledWith(
      expect.objectContaining({
        questions: [],
        groups: [
          expect.objectContaining({
            targets: [expect.objectContaining({ question_ids: [] })]
          })
        ]
      })
    )
  })
})
