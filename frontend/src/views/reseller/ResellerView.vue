<template>
  <AppLayout>
    <div class="reseller space-y-5">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <RouterLink v-if="admin && !listing" class="text-sm text-primary-600" to="/admin/resellers">← 全部代理</RouterLink>
          <h1 class="break-all text-xl font-bold">{{ listing ? '代理管理' : admin ? summary.email || '代理详情' : '代理中心' }}</h1>
          <p class="mt-1 text-xs text-gray-500">
            {{ listing ? '在用户管理中将已注册用户设为代理' : '分成比例 ' + (summary.share ?? '—') + '%' }}
             · 北京时间 · 美元
          </p>
        </div>
        <div class="flex flex-wrap gap-2">
          <button class="btn btn-secondary" :disabled="loading" @click="load()">刷新</button>
          <button v-if="listing" class="btn btn-secondary" @click="open('global-costs',{})">全局分组成本</button>
          <RouterLink v-if="listing" class="btn btn-primary" to="/admin/users">用户管理</RouterLink>
          <template v-if="admin && agent && summary.reseller_id">
            <button class="btn btn-secondary" @click="open('allocate')">调整额度</button>
            <button class="btn btn-secondary" @click="open('configure')">成本配置</button>
            <button class="btn btn-primary" @click="open('preview')">结算收益</button>
          </template>
        </div>
      </div>
      <p v-if="error" role="alert" class="rounded-xl bg-red-50 p-4 text-red-700 dark:bg-red-950 dark:text-red-200">{{ error }}</p>
      <div v-if="listing || tab === 'overview'" class="grid grid-cols-2 gap-3" :class="listing ? 'xl:grid-cols-4' : 'lg:grid-cols-3'">
        <div v-for="k in metrics" :key="k" class="min-w-0 p-4" :class="k === 'available' ? 'highlight' : 'card'">
          <p class="mb-2 text-sm opacity-80">{{ labels[k] }}</p>
          <div class="break-all text-lg font-semibold tabular-nums lg:text-xl" :class="{ 'text-emerald-600 dark:text-emerald-400': k === 'pending' }">
            {{ loading && !summary[k] ? '—' : ['members','agents'].includes(k) ? summary[k] ?? 0 : usd(summary[k]) }}
          </div>
        </div>
      </div>
      <ResellerSignupLink
        v-if="!admin && tab === 'overview' && summary.reseller_id"
        :key="summary.reseller_id"
        :code="summary.signup_code"
        :affiliate-enabled="app.cachedPublicSettings?.affiliate_enabled === true"
      />
      <nav v-if="!listing" aria-label="代理功能" class="grid grid-cols-3 gap-y-2 border-b border-gray-200 sm:flex sm:flex-wrap sm:gap-x-5 dark:border-dark-700">
        <button v-for="t in tabs" :key="t" :aria-current="tab === t ? 'page' : undefined"
          class="shrink-0 border-b-2 px-1 pb-3 text-sm font-medium"
          :class="tab === t ? 'border-primary-500 text-primary-600 dark:text-primary-400' : 'border-transparent text-gray-500 hover:text-primary-600'"
          @click="go(t)">{{ labels[t] }}</button>
      </nav>
      <div v-if="!listing && tab === 'overview'" class="grid gap-4 lg:grid-cols-3">
        <section class="card min-w-0 p-5 lg:col-span-2">
          <div class="flex items-center justify-between gap-3">
            <h2 class="font-semibold">近 14 天经营趋势</h2>
            <button class="text-sm text-primary-600" @click="go('stats')">查看统计 →</button>
          </div>
          <div class="mt-3 h-64"><Line :data="chart" :options="chartOptions" /></div>
        </section>
        <section class="card min-w-0 p-5">
          <h2 class="mb-3 font-semibold">本月用户收益排行</h2>
          <button v-for="(r,i) in leaders" :key="i" :disabled="!r.user_id" class="flex w-full items-center gap-2 py-2 text-left text-sm" @click="drill(r)">
            <span class="text-gray-400">{{ i + 1 }}</span><span class="min-w-0 flex-1 truncate">{{ r.member }}</span>
            <span class="font-semibold text-emerald-600">{{ usd(r.earning) }}</span>
          </button>
          <p v-if="!leaders.length" class="py-12 text-center text-sm text-gray-500">本月暂无收益记录</p>
        </section>
      </div>
      <section v-else class="card min-w-0 overflow-hidden">
        <form class="flex flex-wrap items-center gap-2 p-4" @submit.prevent="load(1)">
          <h2 class="mr-auto basis-full text-base font-semibold sm:basis-auto">{{ tab === 'items' ? '结算单 #' + statement : labels[tab] }}</h2>
          <input v-if="listing || tab === 'members'" v-model.trim="search" aria-label="搜索用户" class="input min-w-0 flex-1 basis-40 sm:max-w-72"
            :placeholder="listing ? '搜索 ID、用户名或邮箱' : 'ID、用户名、邮箱或备注'" />
          <template v-if="tab === 'usage' || tab === 'stats'">
            <select v-if="tab === 'stats'" v-model="dimension" class="input !w-auto" @change="load(1)">
              <option value="">分组日报</option><option value="day">按日期</option><option value="user">按用户</option><option value="group">按分组</option>
            </select>
            <input v-model.trim="user" aria-label="用户 ID" class="input !w-28" placeholder="用户 ID" inputmode="numeric" />
            <input v-model.trim="group" aria-label="分组 ID" class="input !w-28" placeholder="分组 ID" inputmode="numeric" />
            <input v-if="tab === 'usage'" v-model.trim="model" class="input !w-40" placeholder="模型名称" />
            <input v-model="start" type="date" aria-label="开始日期" class="input !w-auto" />
            <input v-model="end" type="date" aria-label="截止日期" class="input !w-auto" />
            <button type="button" class="btn btn-secondary" @click="go(tab)">重置</button>
          </template>
          <button v-if="['agents','members','stats','usage'].includes(tab)" class="btn btn-secondary">查询</button>
          <button v-if="tab === 'stats' || tab === 'usage' || tab === 'items'" type="button" :disabled="exporting || !rows.length" class="btn btn-secondary" @click="download">{{ exporting ? '导出中…' : '导出 CSV' }}</button>
          <button v-if="admin && tab === 'members'" type="button" class="btn btn-primary" @click="open('bind')">绑定用户</button>
          <button v-if="tab === 'items'" type="button" class="btn btn-secondary" @click="go('settlements')">返回结算记录</button>
        </form>
        <div ref="report" class="report">
          <table :class="{ compact }" class="w-full text-left text-sm tabular-nums">
            <thead class="bg-gray-50 text-xs font-medium text-gray-500 dark:bg-dark-800">
              <tr><th v-for="(label,k) in columns" :key="k">{{ label }}</th><th v-if="hasAction">操作</th></tr>
            </thead>
            <tbody class="divide-y divide-gray-100 dark:divide-dark-700">
              <tr v-for="(r,i) in rows" :key="i" class="hover:bg-gray-50 dark:hover:bg-dark-800">
                <td v-for="(label,k) in columns" :key="k" :data-label="label" :class="{ 'text-emerald-600': k === 'earning', 'text-amber-600': k === 'pending', 'long-text': ['notes','email','payload','note'].includes(k) }">
                  <RouterLink v-if="listing && k === 'email'" :to="{query: {id:r.reseller_id}}" class="font-medium text-primary-600">{{ r.email }}</RouterLink>
                  <button v-else-if="k === 'notes' && r.notes" class="line-clamp-2 whitespace-pre-wrap text-left hover:text-primary-600" :title="r.notes" @click="open('notes',r)">{{ r.notes }}</button>
                  <span v-else>{{ format(k,r[k]) }}</span>
                </td>
                <td v-if="hasAction" class="action-cell">
                  <div class="actions text-teal-700 dark:text-teal-300">
                    <template v-if="listing">
                      <RouterLink :to="{query: {id:r.reseller_id}}">详情</RouterLink>
                      <button @click="open('configure',r)">配置</button><button @click="open('allocate',r)">调额</button><button @click="open('preview',r)">结算</button>
                    </template>
                    <template v-else-if="tab === 'members'">
                      <button @click="open('notes',r)">备注</button>
                      <button @click="open('balance',r)">余额</button>
                      <button @click="open('balance-history',r)">余额记录</button>
                      <button @click="open('rate',r)">倍率</button>
                      <button @click="drill(r)">用量</button>
                      <button v-if="admin" :disabled="!r.has_pending" :class="!r.has_pending ? 'text-gray-400' : ''" @click="r.has_pending && open('member-preview',r)">{{ r.has_pending ? '单独结算' : '已结清' }}</button>
                      <button v-if="admin" @click="open('transfer',r)">转移</button>
                      <button v-if="admin" class="text-red-600" @click="open('unbind',r)">解绑</button>
                    </template>
                    <button v-else-if="tab === 'settlements'" @click="statement = Number(r.id); go('items')">结算明细</button>
                    <button v-else-if="!r.member || r.user_id" @click="drill(r)">逐笔记录</button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <p v-if="!rows.length" class="py-14 text-center text-sm text-gray-500">{{ loading ? '正在查询…' : '暂无记录' }}</p>
        <div class="flex flex-wrap items-center justify-between gap-2 border-t border-gray-100 px-4 py-3 text-sm dark:border-dark-700">
          <span>共 {{ total }} 条</span>
          <div class="flex flex-wrap items-center gap-3">
            <button class="btn btn-secondary" :disabled="page === 1 || loading" @click="load(page-1)">上一页</button>
            <span>{{ page }} / {{ Math.max(1,Math.ceil(total/25)) }}</span>
            <button class="btn btn-secondary" :disabled="page*25 >= total || loading" @click="load(page+1)">下一页</button>
          </div>
        </div>
      </section>
      <ResellerBalanceHistory v-if="dialog?.mode === 'balance-history'" :row="dialog.row" :agent="dialog.agent" @close="close" />
      <ResellerActionDialog v-else-if="dialog" :mode="dialog.mode" :row="dialog.row" :agent="dialog.agent" @close="close" @done="done" />
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useElementSize } from '@vueuse/core'
import { Chart as ChartJS, CategoryScale, LinearScale, LineElement, PointElement, Legend, Tooltip } from 'chart.js'
import { Line } from 'vue-chartjs'
import AppLayout from '@/components/layout/AppLayout.vue'
import { useAppStore } from '@/stores/app'
import { resellerAPI, beijingDate, usd, csvContent, type Operation, type Resource, type ReportRow, type ReportParams } from '@/api/reseller'
import ResellerActionDialog from './ResellerActionDialog.vue'
import ResellerBalanceHistory from './ResellerBalanceHistory.vue'
import ResellerSignupLink from './ResellerSignupLink.vue'

ChartJS.register(CategoryScale, LinearScale, LineElement, PointElement, Legend, Tooltip)
const route = useRoute()
const router = useRouter()
const app = useAppStore()
const admin = computed(() => route.name === 'AdminResellers')
const agent = computed(() => admin.value ? Number(route.query.id || 0) : null)
const listing = computed(() => agent.value === 0)
const api = computed(() => resellerAPI(agent.value))
const tab = ref<Resource>('overview')
const tabs = computed<Resource[]>(() => ['overview','members','usage','stats','funds','settlements',...(admin.value ? ['audit' as const] : [])])
const labels: Record<string,string> = {
  agents: '代理总数', members: '名下用户', available: '可分配余额', today_spend: '今日消费', today: '今日收益',
  yesterday: '昨日收益', month_earning: '本月收益', cumulative: '累计收益', paid: '已结算收益', pending: '待结算收益',
  overview: '经营概览', usage: '使用记录', stats: '收益统计', funds: '资金流水', settlements: '结算记录', audit: '操作审计',
  reseller_id: '代理 ID', email: '邮箱', username: '用户名', notes: '用户备注', user_id: '用户 ID', member: '用户', status: '状态', share: '分成比例',
  day: '日期', group_id: '分组 ID', group_name: '分组', rate: '倍率', base_rate: '基础倍率', cost: '成本倍率',
  requests: '请求数', tokens: 'Token', images: '图片', videos: '视频', video_seconds: '视频秒数', spend: '消费', quota: '订阅抵扣',
  profit: '共同收益', earning: '累计收益', started_at: '绑定时间', binding_source: '绑定来源', balance: '账户余额', recoverable: '可回收上限',
  amount: '金额', created_at: '时间', before_amount: '变动前', after_amount: '变动后', kind: '类型', note: '备注', id: '编号', actor_id: '操作人 ID',
  booked_at: '入账时间', input_tokens: '输入', output_tokens: '输出', cache_read: '缓存读取', cache_write: '缓存写入',
  model: '请求模型', overdraft: '透支', below_cost: '倍率异常', settlement_id: '结算单', first_day: '起始日期', last_day: '截止日期',
  users_count: '用户数', groups_count: '分组数', confirmed_at: '结算时间', scope: '结算范围', action: '操作', payload: '详情', items: '结算明细'
}
const metrics = computed(() => listing.value
  ? ['available','agents','members','today_spend','today','pending','paid','cumulative']
  : ['available','members','today_spend','today','yesterday','month_earning','pending','cumulative','paid'])
const adminColumns = 'reseller_id email members available today_spend today pending cumulative share status'
const fields: Partial<Record<Resource,string>> = {
  agents: adminColumns,
  members: 'user_id username email notes balance recoverable spend earning paid pending started_at binding_source',
  usage: 'booked_at user_id group_id group_name model amount earning base_rate cost share input_tokens output_tokens cache_read cache_write images videos video_seconds quota overdraft below_cost settlement_id',
  funds: 'created_at kind user_id amount before_amount after_amount note',
  settlements: 'id confirmed_at scope user_id member first_day last_day amount spend users_count groups_count requests',
  audit: 'created_at actor_id action status payload'
}
const summary = ref<ReportRow>({})
const rows = ref<ReportRow[]>([])
const leaders = ref<ReportRow[]>([])
const trend = ref<ReportRow[]>([])
const error = ref('')
const loading = ref(false)
const exporting = ref(false)
const page = ref(1)
const total = ref(0)
const search = ref('')
const user = ref('')
const group = ref('')
const model = ref('')
const start = ref('')
const end = ref('')
const dimension = ref('')
const statement = ref(0)
const columns = computed<Record<string,string>>(() => {
  const keys = { day:'day', user:'user_id member', group:'group_id group_name' }[dimension.value] ||
    'day user_id member group_id group_name base_rate cost share'
  const value = fields[tab.value] || keys + ' requests tokens images videos spend quota profit earning'
  return Object.fromEntries(value.split(' ').map(k => [k,labels[k]]))
})
// 按侧栏开合后的实际宽度切换布局。用量和多维日报的列更多。
const report = ref<HTMLElement | null>(null)
const { width: reportWidth } = useElementSize(report)
const compact = computed(() => reportWidth.value < (Object.keys(columns.value).length > 11 ? 1920 : 1216))
const hasAction = computed(() => ['agents','members','stats','settlements'].includes(tab.value))
const chartOptions = { responsive:true, maintainAspectRatio:false, interaction: { mode:'index' as const, intersect:false }, scales:{y:{beginAtZero:true}} }
const chart = computed(() => {
  const days = Array.from({length:14},(_,i) => beijingDate(i-13))
  const series = (k:string) => days.map(d => Number(trend.value.find(r => r.day === d)?.[k] || 0))
  return {labels: days.map(d => d.slice(5)),datasets:[
    {label:'消费（美元）',data:series('spend'),borderColor:'#4f78df',backgroundColor:'#4f78df',tension:0.25},
    {label:'收益（美元）',data:series('earning'),borderColor:'#0eaa84',backgroundColor:'#0eaa84',tension:0.25}
  ]}
})
const money = new Set('balance available today_spend today pending cumulative recoverable spend profit earning paid amount quota before_amount after_amount'.split(' '))
const actionLabels: Record<string,string> = {
  signup_bind:'注册自动绑定',signup:'注册链接',manual:'管理员操作',grant:'发放',recover:'回收',allocate:'管理员调额',settlement:'收益结算',
  bind:'绑定',transfer:'转移',unbind:'解绑',balance:'调整余额',notes:'修改用户备注',rate:'调整倍率',configure:'修改配置',
  preview:'结算预览',settle:'结算入账','member-preview':'单独结算预览','member-settle':'单独结算入账',
  active:'启用',disabled:'停用',pending:'处理中',succeeded:'已完成',failed:'失败'
}
function format(k:string,v:ReportRow[string]) {
  if (v == null || v === '') return '—'
  if (money.has(k)) return usd(v)
  if (k === 'scope') return v === 'member' ? '单个用户' : '整体结算'
  if (k === 'share') return v + '%'
  if (k.endsWith('_at')) return new Date(String(v)).toLocaleString('zh-CN',{timeZone:'Asia/Shanghai',hour12:false})
  if (typeof v === 'boolean') return v ? '是' : '否'
  if (['action','kind','status','binding_source'].includes(k)) return actionLabels[String(v)] || v
  if (k === 'payload') return JSON.stringify(v)
  return v
}
type Mode = Operation | 'assign' | 'balance-history'
const dialog = ref<{ mode:Mode; row:ReportRow; agent:number|null } | null>(null)
function open(mode:Mode,row = summary.value) {
  dialog.value = {mode,row,agent:listing.value ? (row.reseller_id || 0) : agent.value}
}
function close() {
  dialog.value = null
  if (route.query.user) void router.replace({query:{}})
}
function done(message?: string) {
  close()
  app.showSuccess(message || '操作已完成')
  void load()
}
function filters():ReportParams {
  return {search:search.value,user_id:user.value||undefined,group_id:group.value||undefined,model:model.value,
    start:start.value,end:end.value,dimension:dimension.value,settlement_id:tab.value === 'items' ? statement.value : undefined}
}
let seq = 0
async function load(n = page.value) {
  const id = ++seq
  loading.value = true
  error.value = ''
  const client = api.value
  const t = tab.value
  try {
    const [sum,list,chartRows,top] = await Promise.all([
      client.report(listing.value ? 'totals' : 'overview'),
      t === 'overview' ? null : client.report(t,{...filters(),page:n}),
      t === 'overview' ? client.report('stats',{dimension:'day',start:beijingDate(-13)}) : null,
      t === 'overview' ? client.report('stats',{dimension:'user',start:beijingDate().slice(0,8)+'01',page_size:6}) : null
    ])
    if (seq!==id) return
    summary.value = sum.items[0] || {}
    rows.value = list?.items || []
    page.value = n
    total.value = list?.total || 0
    trend.value = chartRows?.items || []
    leaders.value = top?.items || []
    if (listing.value && route.query.user && !dialog.value) {
      const match = await client.report('candidates',{ids:[Number(route.query.user)]})
      if (seq===id && match.items[0]) open('assign',match.items[0])
    }
  } catch(e) { if (seq===id) {error.value=(e as Error).message;rows.value=[];summary.value={};leaders.value=[];trend.value=[]} }
  finally { if (seq===id) loading.value=false }
}
function go(next:Resource,from?:ReportRow) {
  tab.value=next
  rows.value=[]
  search.value=model.value=dimension.value=''
  user.value=String(from?.user_id || '')
  group.value=String(from?.group_id || '')
  if (from?.day) start.value=end.value=from.day
  else if (!from) start.value=end.value=''

  void load(1)
}
function drill(row:ReportRow) { go('usage',row) }
watch(()=>route.fullPath,()=>{
  summary.value={}
  dialog.value=null
  go(listing.value?'agents':'overview')
},{immediate:true})
async function download() {
  exporting.value=true
  try {
    const cols=columns.value
    const records=await api.value.all(tab.value,filters())
    const url=URL.createObjectURL(new Blob([csvContent(records,cols)],{type:'text/csv;charset=utf-8'}))
    const link=document.createElement('a')
    link.href=url
    link.download=labels[tab.value]+'-'+beijingDate()+'.csv'
    link.click()
    setTimeout(()=>URL.revokeObjectURL(url),1000)
  } catch(e) {app.showError((e as Error).message)}
  finally {exporting.value=false}
}
</script>

<style scoped>
.reseller { min-width: 0; max-width: 100%; }
.highlight { background: linear-gradient(120deg,#124e60,#107b73); color:white; border-radius: 12px; }
th,td { padding: .75rem; overflow-wrap: anywhere; }
th { white-space: nowrap; }
.long-text { max-width: 15rem; }
.actions { display: flex; flex-wrap: wrap; gap: .25rem; }
.actions > * {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-height: 2.5rem;
  padding: 0 .5rem;
  font-weight: 500;
  white-space: nowrap;
}
.actions > *:hover { text-decoration: underline; }
.compact, .compact tbody { display: block; }
.compact thead { display: none; }
.compact tr {
  display: grid;
  grid-template-columns: repeat(auto-fit,minmax(min(100%, 9rem),1fr));
  gap: .75rem 1rem;
  padding: 1rem;
}
.compact td { min-width: 0; max-width: none; padding: 0; }
.compact td[data-label]::before { display: block; content: attr(data-label); font-size: .75rem; color: #748598; }
.compact .action-cell { grid-column: 1 / -1; }
.compact .actions > * { background: rgb(13 148 136 / 7%); border-radius: .375rem; min-width: 2.75rem; }
@media (max-width: 639px) {
  .compact tr { grid-template-columns: repeat(2,minmax(0,1fr)); }
  .compact .long-text { grid-column: 1 / -1; }
}
button:disabled { cursor: not-allowed; opacity: .48; }
</style>
