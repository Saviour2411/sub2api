<template>
  <BaseDialog :show="true" :title="titles[action]" :width="editingCosts || action === 'bind' ? 'wide' : 'normal'" @close="close">
    <form class="space-y-4 text-sm" @submit.prevent="submit">
      <div v-if="action !== 'global-costs' && !pending" class="rounded-xl bg-gray-50 px-4 py-3 dark:bg-dark-800">
        <div class="break-all font-medium">{{ row.email || ('代理 #' + agent) }}</div>
        <div v-if="action === 'member-preview' || action === 'member-settle'" class="mt-1 text-gray-500">代理 #{{ agent }} · 用户 ID {{ row.user_id }}</div>
        <div v-if="action === 'balance'" class="mt-1 text-gray-500">
          用户余额 {{ usd(row.balance) }} · 可回收上限 {{ usd(row.recoverable) }}
        </div>
        <div v-else-if="action === 'allocate'" class="mt-1 text-gray-500">当前可分配 {{ usd(row.available) }}</div>
        <div v-else-if="action === 'member-preview'" class="mt-1 text-amber-600">当前待结算收益 {{ usd(row.pending) }}</div>
      </div>
      <p v-if="loading">正在加载…</p>
      <div v-else-if="pending" role="status" class="space-y-2">
        <template v-if="pending.settlement_id">
          <p>代理 #{{ agent }} 的结算单 #{{ pending.settlement_id }} 正在入账，请勿重复提交。</p>
          <p class="text-gray-500">关闭窗口后任务会继续处理。可在操作审计中查看状态，入账后可查看结算记录。</p>
        </template>
        <p v-else>正在统计待结算收益，预览完成后仍需确认入账。</p>
      </div>
      <template v-else-if="ready">
        <ResellerCostEditor v-if="editingCosts" ref="editor" :global="action === 'global-costs'" :rows="options" :initial-share="row.share" />
        <template v-else-if="action === 'bind'">
          <div class="flex gap-2">
            <input v-model="search" class="input" placeholder="按用户 ID、用户名或邮箱搜索" @keydown.enter.prevent="candidates(1)" />
            <button type="button" class="btn btn-secondary shrink-0" @click="candidates(1)">搜索</button>
          </div>
          <label v-for="u in options" :key="u.user_id" class="flex items-center gap-3 break-all">
            <input type="checkbox" :checked="!!selected[Number(u.user_id)]" :disabled="!!u.reseller_id" @change="toggle(u)" />
            <span>#{{ u.user_id }} {{ u.email }} <small v-if="u.owner" class="text-gray-500">已归属 {{ u.owner }}</small></span>
          </label>
          <div class="flex items-center justify-between">
            <span>已选择 {{ Object.keys(selected).length }} 位用户</span>
            <div class="flex gap-3">
              <button type="button" :disabled="page <= 1" @click="candidates(page - 1)">上一页</button>
              <button type="button" :disabled="page * 10 >= total" @click="candidates(page + 1)">下一页</button>
            </div>
          </div>
        </template>
        <template v-else-if="action === 'transfer' || action === 'unbind' || action === 'assign'">
          <p v-if="row.binding_id" class="rounded-xl bg-amber-50 p-3 text-amber-800 dark:bg-amber-950 dark:text-amber-200">
            当前代理 {{ row.owner || ('#' + agent) }} 剩余发放额 {{ usd(row.remaining) }} 将留给用户，之后无法回收。用户倍率保持不变。
          </p>
          <label v-if="action !== 'unbind'" class="block">目标代理
            <select v-model="destination" required class="input mt-1">
              <option :value="0" disabled>请选择代理</option>
              <option v-for="u in options" :key="u.reseller_id" :value="u.reseller_id" :disabled="u.status !== 'active'">
                #{{ u.reseller_id }} {{ u.email }}{{ u.status !== 'active' ? '（已停用）' : '' }}
              </option>
            </select>
          </label>
          <button v-if="action === 'assign' && row.binding_id" type="button" class="text-red-600" @click="action = 'unbind'">改为解除绑定</button>
        </template>
        <template v-else-if="action === 'notes'">
          <label class="block">用户备注
            <textarea v-model="notes" class="input mt-1" rows="5" placeholder="填写备注，留空保存可清除" />
          </label>
          <p class="text-gray-500 dark:text-gray-400">管理员和当前所属代理均可查看、修改此备注。转绑后新代理也可见。</p>
        </template>
        <template v-else-if="action === 'allocate' || action === 'balance'">
          <label class="block">操作
            <select v-model="sign" class="input mt-1">
              <option value="">{{ action === 'allocate' ? '增加可分配余额' : '发放到用户余额' }}</option>
              <option value="-">{{ action === 'allocate' ? '减少可分配余额' : '收回未消费发放额' }}</option>
            </select>
          </label>
          <label class="block">金额（美元）<input v-model.trim="amount" class="input mt-1" placeholder="0.00" inputmode="decimal" required /></label>
          <label class="block">备注<input v-model.trim="note" maxlength="150" class="input mt-1" /></label>
          <p v-if="action === 'balance'" class="text-gray-500">可分配余额与用户余额将等额反向变动。回收时还会核验在途占用。</p>
        </template>
        <template v-else-if="action === 'rate'">
          <label v-if="current" class="block">余额分组
            <select v-model="group" required class="input mt-1" @change="chooseRate">
              <option v-for="g in options" :key="g.group_id" :value="g.group_id">{{ g.group_name }}</option>
            </select>
          </label>
          <label v-if="current" class="block">用户倍率（{{ current.cost }} ～ {{ current.ceiling }}）
            <input v-model.trim="rate" required inputmode="decimal" class="input mt-1" />
          </label>
          <p v-else>没有可调整的余额分组。未配置成本的分组按原倍率计费，不参与分成。</p>
        </template>
        <template v-else-if="action === 'preview' || action === 'member-preview'">
          <label class="block">结算范围
            <select v-model="byDay" class="input mt-1">
              <option :value="false">结清至今</option><option :value="true">按截止日期</option>
            </select>
          </label>
          <input v-if="byDay" v-model="cutoff" type="date" class="input" :max="beijingDate(-1)" required />
          <p class="text-gray-500">北京时间自然日。预览后新入账的收益留到下一期。</p>
        </template>
        <template v-else-if="action === 'settle'">
          <div class="space-y-2">
            <p>结算单 #{{ preview.id }} {{ preview.first_day }} 至 {{ preview.last_day }}</p>
            <p>{{ preview.users_count }} 位用户 · {{ preview.groups_count }} 个分组 · {{ preview.requests }} 笔消费</p>
            <p>参与分成的消费 {{ usd(preview.spend) }}</p>
            <p class="text-lg font-semibold text-primary-600">转入可分配余额 {{ usd(preview.amount) }}</p>
          </div>
        </template>
        <template v-else-if="action === 'member-settle'">
          <div class="space-y-2">
            <p>用户 {{ row.email }}（ID {{ row.user_id }}）</p>
            <p>结算单 #{{ preview.id }} {{ preview.first_day }} 至 {{ preview.last_day }}</p>
            <p>{{ preview.requests }} 笔消费 · 参与分成的消费 {{ usd(preview.spend) }}</p>
            <p class="text-lg font-semibold text-primary-600">转入代理可分配余额 {{ usd(preview.amount) }}</p>
          </div>
        </template>
      </template>
      <p v-if="error" role="alert" class="break-words text-red-600">{{ error }}</p>
      <div class="flex justify-end gap-2 border-t border-gray-100 pt-4 dark:border-dark-700">
        <button type="button" class="btn btn-secondary" :disabled="saving" @click="close">{{ pending ? '关闭' : '取消' }}</button>
        <button v-if="pending && error" type="button" class="btn btn-primary" @click="pollSettlement">重新查询</button>
        <button v-if="!pending" class="btn btn-primary" :disabled="loading || !ready || saving || (action === 'rate' && !current)">
          {{ saving ? '处理中…' : editingCosts ? '保存配置' : action === 'notes' ? '保存备注' : action === 'preview' || action === 'member-preview' ? '预览结算' : '确认' + titles[action] }}
        </button>
      </div>
    </form>
  </BaseDialog>
  <TotpStepUpDialog :controller="stepUp" />
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { beijingDate, resellerAPI, usd, type ReportRow, type Operation } from '@/api/reseller'
import { useStepUp, isStepUpCancelled } from '@/composables/useStepUp'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ResellerCostEditor from './ResellerCostEditor.vue'

const titles = { allocate: '调额', balance: '调整余额', notes: '编辑用户备注', rate: '调整倍率', configure: '配置成本与分成', 'global-costs': '全局分组成本', bind: '批量绑定', unbind: '解绑', transfer: '转移', assign: '设置所属代理', preview: '收益结算', settle: '结算入账', 'member-preview': '单独结算收益', 'member-settle': '单独结算收益' }
const props = defineProps<{ agent: number | null; row: ReportRow; mode: keyof typeof titles }>()
const emit = defineEmits<{ close: []; done: [message?: string] }>()
const action = ref(props.mode)
const stepUp = useStepUp()
const api = resellerAPI(props.agent)
const options = ref<ReportRow[]>([])
const error = ref('')
const loading = ref(true)
const saving = ref(false)
const ready = ref(false)
const search = ref('')
const selected = ref<Record<number, ReportRow>>({})
const page = ref(1)
const total = ref(0)
const amount = ref('')
const sign = ref('')
const note = ref('')
const notes = ref(props.row.notes ?? '')
const destination = ref(0)
const editingCosts = computed(() => action.value === 'configure' || action.value === 'global-costs')
const editor = ref<InstanceType<typeof ResellerCostEditor> | null>(null)
const group = ref(0)
const rate = ref('')
const preview = ref<ReportRow>({})
const pending = ref<ReportRow | null>(null)
const settlement = computed(() => props.mode === 'preview' || props.mode === 'member-preview')
let pollTimer: number | undefined
let disposed = false
onBeforeUnmount(() => {
  disposed = true
  window.clearTimeout(pollTimer)
})

function showSettlement(result: ReportRow) {
  if (disposed) return
  if (pending.value && result.operation_id !== pending.value.operation_id) {
    error.value = '未能匹配结算任务，请重新查询。'
    return
  }
  if (result.status === 'pending' && result.operation_id) {
    pending.value = result
    pollTimer = window.setTimeout(pollSettlement, 1500)
    return
  }
  const confirming = pending.value?.settlement_id || action.value === 'settle' || action.value === 'member-settle'
  if (result.status === 'failed') {
    error.value = result.message || '结算处理失败，请重新预览'
    action.value = props.mode
    lastBody = ''
  } else if (result.status !== 'succeeded' || !(confirming ? result.operation_id : result.id)) {
    error.value = '未能确认结算状态，请查看操作审计。'
    return
  } else if (confirming) {
    emit('done', '结算已入账')
  } else {
    preview.value = result
    action.value = props.mode === 'preview' ? 'settle' : 'member-settle'
  }
  pending.value = null
}

async function pollSettlement() {
  if (!pending.value) return
  error.value = ''
  try {
    showSettlement(await api.settlementStatus(pending.value.operation_id))
  } catch {
    error.value = '暂时无法查询处理结果，请重新查询，无需重复提交。'
  }
}
const byDay = ref(false)
const cutoff = ref(beijingDate(-1))
const current = computed(() => options.value.find(g => g.group_id === group.value))
function chooseRate() { rate.value = String(current.value?.rate ?? '') }
function close() { if (!saving.value) emit('close') }
function toggle(u: ReportRow) {
  const id = Number(u.user_id)
  if (selected.value[id]) delete selected.value[id]
  else selected.value[id] = u
}
async function candidates(n: number) {
  try {
    const result = await api.report('candidates', { search: search.value, page: n, page_size: 10 })
    options.value = result.items
    page.value = n
    total.value = result.total
  } catch (e) { error.value = (e as Error).message }
}
onMounted(async () => {
  try {
    if (settlement.value) {
      const currentTask = await api.settlementStatus()
      if (currentTask.status === 'pending') showSettlement(currentTask)
    } else if (action.value === 'rate') {
      options.value = await api.all('rates', { user_id: props.row.user_id })
      group.value = options.value[0]?.group_id ?? 0
      chooseRate()
    } else if (editingCosts.value) {
      options.value = await api.all('groups')
    } else if (action.value === 'bind') await candidates(1)
    else if (['transfer', 'assign'].includes(action.value)) {
      options.value = (await resellerAPI(0).all('agents')).filter(u => u.reseller_id !== (props.row.reseller_id || props.agent))
    }
    ready.value = true
  } catch (e) {
    error.value = settlement.value && (e as { status?: number }).status === 0
      ? '暂时无法查询结算状态，请关闭窗口后重试。'
      : (e as Error).message
  }
  finally { loading.value = false }
})

let lastBody = ''
let operationKey = ''
async function submit() {
  if (saving.value || pending.value || !ready.value) return
  const row = props.row
  const op: Operation = action.value === 'assign' ? (row.binding_id ? 'transfer' : 'bind') : action.value
  let target = props.agent
  let body: object = {}
  error.value = ''
  if (op === 'allocate' || op === 'balance') {
    if (!/^\d+(\.\d{1,8})?$/.test(amount.value) || Number(amount.value) <= 0) { error.value = '请填写正数，最多 8 位小数'; return }
    body = { user_id: row.user_id, binding_id: row.binding_id, amount: sign.value + amount.value, note: note.value }
  } else if (op === 'notes') {
    body = { user_id: row.user_id, binding_id: row.binding_id, notes: notes.value.trim(), previous_notes: row.notes ?? '' }
  } else if (op === 'rate') {
    if (!current.value) return
    body = { user_id: row.user_id, binding_id: row.binding_id, group_id: group.value, rate: rate.value }
  } else if (op === 'configure' || op === 'global-costs') {
    if (!editor.value) return
    try { body = editor.value.changes() }
    catch (e) { error.value = (e as Error).message; return }
  } else if (op === 'preview') body = { cutoff: byDay.value ? cutoff.value : '' }
  else if (op === 'member-preview') body = { user_id: row.user_id, binding_id: row.binding_id, cutoff: byDay.value ? cutoff.value : '' }
  else if (op === 'settle' || op === 'member-settle') body = { settlement_id: preview.value.id }
  else {
    if (action.value === 'assign' || op === 'transfer') {
      if (!destination.value) { error.value = '请选择目标代理'; return }
      target = destination.value
    } else if (op === 'unbind') target = row.reseller_id || target
    const users = action.value === 'bind' ? Object.values(selected.value) : [row]
    if (!users.length) { error.value = '请选择用户'; return }
    body = { targets: users.map(u => ({ user_id: u.user_id, binding_id: u.binding_id ?? 0, remaining: String(u.remaining ?? '0') })) }
  }
  if (settlement.value) body = { ...body, async: true }
  saving.value = true
  try {
    const fingerprint = JSON.stringify([target, op, body])
    if (lastBody !== fingerprint) {
      operationKey = Array.from(crypto.getRandomValues(new Uint32Array(4)), n => n.toString(16).padStart(8, '0')).join('')
      lastBody = fingerprint
    }
    const run = () => resellerAPI(target).change(op, body, operationKey)
    const result = await (target == null ? run() : stepUp.run(run))
    if (settlement.value) showSettlement(result)
    else if (op === 'notes') emit('done', '用户备注已保存')
    else if (op === 'global-costs') emit('done', '已保存全局成本，自动上调 ' + result.adjusted_rates + ' 条用户倍率')
    else emit('done')
  } catch (e) {
    if (isStepUpCancelled(e)) return
    const failure = e as { status?: number; code?: string; message: string }
    if (settlement.value && failure.status === 0) {
      const timeout = failure.code === 'ECONNABORTED' || failure.code === 'ETIMEDOUT'
      error.value = (timeout ? '提交超时' : '连接中断') + '，结果尚未确认。可在本窗口重试同一操作，系统会防止重复入账。'
    } else error.value = failure.message
  }
  finally { saving.value = false }
}
</script>
