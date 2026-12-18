<template>
  <BaseDialog :show="true" title="余额变动记录" @close="$emit('close')">
    <div class="space-y-3 text-sm tabular-nums">
      <div class="space-y-2 rounded-lg bg-gray-50 p-3 dark:bg-dark-800">
        <p class="break-all font-medium">#{{ row.user_id }} · {{ row.email }}</p>
        <div class="grid grid-cols-2 gap-3">
          <div>当前余额<p class="break-all text-lg font-semibold">{{ history ? usd(history.balance) : '—' }}</p></div>
          <div>累计充值<p class="break-all text-lg font-semibold">{{ history ? usd(history.total_recharged) : '—' }}</p></div>
        </div>
        <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">含绑定前记录。累计充值仅统计充值兑换和管理员增加的余额。</p>
      </div>
      <div class="flex flex-wrap items-center justify-between gap-2">
        <select v-model="kind" aria-label="变动类型" class="input !w-auto" :disabled="loading" @change="load(1)">
          <option value="">全部变动</option>
          <option value="adjustments">充值与调整（不含消费）</option>
          <option v-for="(name,key) in kinds" :key="key" :value="key">{{ name }}</option>
        </select>
        <span class="text-xs text-gray-500 dark:text-gray-400">北京时间 · 美元</span>
      </div>
      <p v-if="loading" class="py-8 text-center">正在查询…</p>
      <div v-else-if="error" role="alert" class="space-y-2 py-6 text-center text-red-600">
        <p>{{ error }}</p>
        <button class="btn btn-secondary" @click="load(page)">重试</button>
      </div>
      <p v-else-if="!history?.items.length" class="py-8 text-center text-gray-500">暂无余额变动记录</p>
      <ul v-else class="max-h-[42dvh] divide-y divide-gray-100 overflow-y-auto dark:divide-dark-700">
        <li v-for="(item,i) in history.items" :key="i" class="py-3 pr-1">
          <div class="flex flex-wrap items-center justify-between gap-x-3">
            <span>{{ kinds[item.kind] }}</span>
            <span class="break-all font-semibold" :class="Number(item.amount) < 0 ? 'text-red-600 dark:text-red-400' : 'text-emerald-600 dark:text-emerald-400'">
              {{ Number(item.amount) > 0 ? '+' : '' }}{{ usd(item.amount) }}
            </span>
          </div>
          <div class="mt-1 flex flex-wrap justify-between gap-x-2 text-xs leading-5 text-gray-500 dark:text-gray-400">
            <time :datetime="item.created_at">{{ new Date(item.created_at).toLocaleString('zh-CN',{ timeZone:'Asia/Shanghai', hour12:false }) }}</time>
            <span v-if="item.user_before != null && item.user_after != null" class="break-all">{{ usd(item.user_before) }} → {{ usd(item.user_after) }}</span>
          </div>
        </li>
      </ul>
    </div>
    <template #footer>
      <div class="flex flex-wrap items-center justify-center gap-3 text-sm">
        <button class="btn btn-secondary" :disabled="loading || page === 1" @click="load(page-1)">上一页</button>
        <span>第 {{ page }} 页</span>
        <button class="btn btn-secondary" :disabled="loading || !history?.has_more" @click="load(page+1)">下一页</button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { resellerAPI, usd, type ReportRow, type MemberHistory } from '@/api/reseller'

const props = defineProps<{ agent: number | null; row: ReportRow }>()
defineEmits<{ close: [] }>()
const kinds: Record<string,string> = {
  balance: '充值兑换', admin_balance: '管理员调账', reseller_grant: '代理发放', reseller_recover: '代理回收',
  affiliate_balance: '返利转入', temporary_credit: '临时授信', promo_bonus: '优惠码赠送', refund: '退款扣回', usage: '消费扣款'
}
const kind = ref('')
const page = ref(1)
const history = ref<MemberHistory>()
const loading = ref(false)
const error = ref('')
async function load(n: number) {
  loading.value = true
  page.value = n
  error.value = ''
  history.value = undefined
  try {
    history.value = await resellerAPI(props.agent).balanceHistory(props.row, kind.value, n)
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    loading.value = false
  }
}
onMounted(() => load(1))
</script>
