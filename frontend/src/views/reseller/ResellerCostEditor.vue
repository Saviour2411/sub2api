<template>
  <div class="space-y-3">
    <p v-if="global" class="leading-6 text-gray-600 dark:text-gray-300">
      仅影响跟随全局的代理。涨价会同步上调低于新成本的用户倍率，降价保留用户现价。清空成本将取消该组的全部跟随关系。
    </p>
    <div v-else class="flex flex-wrap items-end justify-between gap-3">
      <label class="block">代理分成（%）
        <input v-model.trim="share" class="input mt-1 max-w-36" inputmode="decimal" required />
      </label>
      <button type="button" class="btn btn-secondary" :disabled="!eligible.length" @click="followAll">
        未配置分组跟随全局（{{ eligible.length }}）
      </button>
    </div>
    <p class="text-sm leading-6 text-gray-500 dark:text-gray-400">
      {{ global ? '留空表示未配置，填 0 表示零成本。' : '不参与的分组按分组原倍率计费，代理无法调价，不获得分成。' }}变更仅影响后续入账。
    </p>
    <div class="divide-y divide-gray-100 rounded-xl border border-gray-200 dark:divide-dark-700 dark:border-dark-700">
      <div v-for="g in groups" :key="g.id" class="grid gap-3 p-3 sm:grid-cols-[minmax(0,1fr)_10rem_9rem] sm:items-center">
        <div class="min-w-0">
          <div class="break-words font-medium">{{ g.name }}</div>
          <div class="mt-1 text-xs text-gray-500 dark:text-gray-400">
            原倍率 {{ g.ceiling }} · {{ global ? g.followers + ' 位代理跟随' : '全局成本 ' + (g.shared || '未配置') }}
          </div>
        </div>
        <div v-if="global" class="text-sm text-gray-500 dark:text-gray-400">
          <span v-if="g.shared && !g.value" class="text-amber-700 dark:text-amber-300">将取消跟随</span>
          <span v-else-if="g.shared && Number(g.value) > Number(g.shared)" class="text-amber-700 dark:text-amber-300">
            将从 {{ g.shared }} 上调
          </span>
          <span v-else>当前 {{ g.shared || '未设置' }}</span>
        </div>
        <select v-else v-model="g.mode" class="input" :aria-label="g.name + ' 成本来源'">
          <option value="off">不参与</option>
          <option value="global" :disabled="!g.shared">跟随全局</option>
          <option value="custom">单独设置</option>
        </select>
        <input v-if="global || g.mode === 'custom'" v-model.trim="g.value" class="input" inputmode="decimal"
          :aria-label="g.name + ' 成本倍率'" :required="!global" :placeholder="global ? '未配置' : '填写成本倍率'" />
        <span v-else-if="g.mode === 'global'" class="font-medium text-primary-600 dark:text-primary-400">成本 {{ g.shared }}</span>
        <span v-else class="text-gray-500 dark:text-gray-400">按原倍率计费</span>
      </div>
      <div v-if="!groups.length" class="p-5 text-center text-gray-500">暂无余额分组</div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import type { ReportRow } from '@/api/reseller'

const props = defineProps<{ global: boolean; rows: ReportRow[]; initialShare?: ReportRow[string] }>()
const share = ref(String(props.initialShare ?? 35))
const groups = ref(props.rows.map(g => ({
  id: Number(g.group_id),
  name: String(g.group_name),
  ceiling: Number(g.ceiling),
  followers: Number(g.followers ?? 0),
  shared: String(g.global_cost ?? ''),
  mode: g.follows_global ? 'global' : g.cost != null ? 'custom' : 'off',
  value: String((props.global ? g.global_cost : g.cost) ?? '')
})))
const eligible = computed(() => groups.value.filter(g => g.mode === 'off' && g.shared !== ''))
function followAll() {
  for (const g of eligible.value) g.mode = 'global'
}

function changes() {
  const costs: Record<number, string> = {}
  const previous: Record<number, string> = {}
  const follow: number[] = []
  for (const g of groups.value) {
    if (props.global) {
      if (g.value === g.shared) continue
      previous[g.id] = g.shared
    } else if (g.mode !== 'custom') {
      if (g.mode === 'global') follow.push(g.id)
      continue
    }
    if (!(props.global && g.value === '') && (!/^\d+(\.\d{1,4})?$/.test(g.value) || Number(g.value) > g.ceiling)) {
      throw new Error(g.name + ' 成本应为 0～' + g.ceiling + '，最多四位小数')
    }
    costs[g.id] = g.value
  }
  if (props.global) {
    if (!Object.keys(costs).length) throw new Error('请先修改全局成本')
    return { costs, previous_costs: previous }
  }
  return { share: share.value, costs, global_groups: follow }
}
defineExpose({ changes })
</script>
