<template>
  <section class="card space-y-3 p-4 sm:p-5">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <h2 class="font-semibold">邀请用户</h2>
      <label v-if="affiliateEnabled" class="flex cursor-pointer items-center gap-2 text-sm">
        <input v-model="includeAffiliate" type="checkbox" class="rounded border-gray-300 text-primary-600" />
        同时参与邀请返利
      </label>
    </div>
    <p class="text-sm text-gray-600 dark:text-dark-300">
      新用户通过此链接注册后将自动加入你的名下。已有账号不受影响。
    </p>
    <div v-if="link" class="flex flex-wrap items-center gap-3">
      <code class="min-w-0 grow basis-64 select-all break-all rounded-lg bg-gray-50 px-3 py-2.5 text-sm dark:bg-dark-800">{{ link }}</code>
      <button class="btn btn-primary w-full gap-2 sm:w-auto" type="button" @click="copyToClipboard(link, '注册链接已复制')">
        <Icon :name="copied ? 'check' : 'copy'" size="sm" />
        {{ copied ? '已复制' : '复制链接' }}
      </button>
    </div>
    <div v-else-if="failed" role="alert" class="flex items-center gap-3 text-sm">
      暂时无法获取注册链接
      <button type="button" class="text-primary-600" @click="loadCode">重试</button>
    </div>
    <p v-else class="text-sm text-gray-500">正在获取注册链接…</p>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import userAPI from '@/api/user'
import Icon from '@/components/icons/Icon.vue'
import { useClipboard } from '@/composables/useClipboard'

const props = defineProps<{ code?: string | null; affiliateEnabled: boolean }>()
const { copyToClipboard, copied } = useClipboard()
const includeAffiliate = ref(false)
const fallbackCode = ref('')
const failed = ref(false)
const link = computed(() => {
  const agent = props.code || fallbackCode.value
  if (!agent) return ''
  const params = new URLSearchParams({ agent })
  if (props.affiliateEnabled && includeAffiliate.value) params.set('aff', agent)
  return `${window.location.origin}/register?${params}`
})

// 老账号可能从未生成过邀请码，沿用现有接口按需初始化。
async function loadCode() {
  if (props.code) return
  failed.value = false
  try {
    fallbackCode.value = (await userAPI.getAffiliateDetail()).aff_code
    failed.value = !fallbackCode.value
  } catch {
    failed.value = true
  }
}
watch(() => props.code, loadCode, { immediate: true })
watch(link, () => { copied.value = false })
</script>
