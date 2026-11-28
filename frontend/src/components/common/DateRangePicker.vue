<template>
  <div class="relative min-w-0 max-w-full" ref="containerRef">
    <button
      type="button"
      @click="toggle"
      :class="['date-picker-trigger', isOpen && 'date-picker-trigger-open']"
    >
      <span class="date-picker-icon">
        <Icon name="calendar" size="sm" />
      </span>
      <span class="date-picker-value">
        {{ displayValue }}
      </span>
      <span class="date-picker-chevron">
        <Icon
          name="chevronDown"
          size="sm"
          :class="['transition-transform duration-200', isOpen && 'rotate-180']"
        />
      </span>
    </button>

    <Teleport to="body">
      <Transition name="date-picker-dropdown">
        <div
          v-if="isOpen"
          ref="dropdownRef"
          class="date-picker-dropdown"
          :class="instanceId"
          :style="dropdownStyle"
          @click.stop
          @mousedown.stop
        >
          <!-- 快捷范围 -->
          <div class="date-picker-presets">
            <button
              v-for="preset in presets"
              :key="preset.value"
              @click="selectPreset(preset)"
              :class="['date-picker-preset', isPresetActive(preset) && 'date-picker-preset-active']"
            >
              {{ t(preset.labelKey) }}
            </button>
          </div>

          <div class="date-picker-divider"></div>

          <!-- 自定义日期范围 -->
          <div class="date-picker-custom" :class="{ 'date-picker-custom-time': withTime }">
            <div class="date-picker-field">
              <label :for="`${instanceId}-start`" class="date-picker-label">{{ t(withTime ? 'dates.startDateTime' : 'dates.startDate') }}</label>
              <input
                :id="`${instanceId}-start`"
                :type="withTime ? 'datetime-local' : 'date'"
                :step="withTime ? 1 : undefined"
                v-model="localStartDate"
                :max="localEndDate || maximumDate()"
                class="date-picker-input"
                @change="onDateChange"
              />
            </div>
            <div v-if="!withTime" class="date-picker-separator">
              <Icon name="arrowRight" size="sm" class="text-gray-400" />
            </div>
            <div class="date-picker-field">
              <label :for="`${instanceId}-end`" class="date-picker-label">{{ t(withTime ? 'dates.endDateTimeExclusive' : 'dates.endDate') }}</label>
              <input
                :id="`${instanceId}-end`"
                :type="withTime ? 'datetime-local' : 'date'"
                :step="withTime ? 1 : undefined"
                v-model="localEndDate"
                :min="localStartDate"
                :max="maximumDate()"
                class="date-picker-input"
                @change="onDateChange"
              />
            </div>
          </div>

          <p v-if="!rangeValid" class="px-3 pb-2 text-xs text-rose-600" role="alert">{{ t('dates.invalidRange') }}</p>

          <!-- 应用按钮 -->
          <div class="date-picker-actions">
            <button @click="apply" :disabled="!rangeValid" class="date-picker-apply">
              {{ t('dates.apply') }}
            </button>
          </div>
        </div>
      </Transition>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch, onMounted, onUnmounted, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import { formatLocalDateTime, getLast24HoursRange, parseRangeBoundary, toDateTimeInput } from '@/utils/dateTimeRange'

interface DatePreset {
  labelKey: string
  value: string
  getRange: () => { start: string; end: string }
}

interface Props {
  startDate: string
  endDate: string
  withTime?: boolean
}

interface Emits {
  (e: 'update:startDate', value: string): void
  (e: 'update:endDate', value: string): void
  (e: 'change', range: { startDate: string; endDate: string; preset: string | null }): void
}

const props = withDefaults(defineProps<Props>(), { withTime: false })
const emit = defineEmits<Emits>()

const { t, locale } = useI18n()

const instanceId = `date-picker-${Math.random().toString(36).substring(2, 9)}`
const dropdownViewportPadding = 12
const dropdownPreferredWidth = 320
const inputValue = (value: string, end = false) => props.withTime ? toDateTimeInput(value, end) : value

const isOpen = ref(false)
const containerRef = ref<HTMLElement | null>(null)
const dropdownRef = ref<HTMLElement | null>(null)
const localStartDate = ref(inputValue(props.startDate))
const localEndDate = ref(inputValue(props.endDate, true))
const activePreset = ref<string | null>('last24Hours')
let appliedPreset: { start: string; end: string; value: string | null } | null = null
const triggerRect = ref<DOMRect | null>(null)
const dropdownPosition = ref<'bottom' | 'top'>('bottom')

const dropdownStyle = computed(() => {
  if (!triggerRect.value) return {}

  const rect = triggerRect.value
  const viewportWidth = window.innerWidth || dropdownPreferredWidth + dropdownViewportPadding * 2
  const maxWidth = Math.max(0, viewportWidth - dropdownViewportPadding * 2)
  const width = Math.min(dropdownPreferredWidth, maxWidth)
  const maxLeft = Math.max(dropdownViewportPadding, viewportWidth - width - dropdownViewportPadding)
  const left = Math.min(Math.max(rect.left, dropdownViewportPadding), maxLeft)
  const style: Record<string, string> = {
    position: 'fixed',
    left: `${left}px`,
    width: `${width}px`,
    zIndex: '100000020'
  }

  if (dropdownPosition.value === 'top') {
    style.bottom = `${window.innerHeight - rect.top + 8}px`
  } else {
    style.top = `${rect.bottom + 8}px`
  }

  return style
})

const today = () => formatDateToString(new Date())

// Tomorrow's date - used for max date to handle timezone differences
// When user is in a timezone behind the server, "today" on server might be "tomorrow" locally
const tomorrow = () => {
  const d = new Date()
  d.setDate(d.getDate() + 1)
  return formatDateToString(d)
}

const maximumDate = () => props.withTime ? `${tomorrow()}T23:59:59` : tomorrow()
const rangeValid = computed(() => {
  const start = parseRangeBoundary(localStartDate.value)
  const end = parseRangeBoundary(localEndDate.value, !props.withTime)
  const maximum = parseRangeBoundary(maximumDate(), !props.withTime)
  return !!start && !!end && !!maximum && end > start && end <= maximum
})

// 按本地时区格式化为 YYYY-MM-DD。
const formatDateToString = (date: Date): string => {
  const year = date.getFullYear()
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${year}-${month}-${day}`
}

const presets: DatePreset[] = [
  {
    labelKey: 'dates.today',
    value: 'today',
    getRange: () => {
      const t = today()
      return { start: t, end: t }
    }
  },
  {
    labelKey: 'dates.yesterday',
    value: 'yesterday',
    getRange: () => {
      const d = new Date()
      d.setDate(d.getDate() - 1)
      const yesterday = formatDateToString(d)
      return { start: yesterday, end: yesterday }
    }
  },
  {
    labelKey: 'dates.last24Hours',
    value: 'last24Hours',
    getRange: () => {
      const end = new Date()
      const start = new Date(end.getTime() - 24 * 60 * 60 * 1000)
      return {
        start: formatDateToString(start),
        end: formatDateToString(end)
      }
    }
  },
  {
    labelKey: 'dates.last7Days',
    value: '7days',
    getRange: () => {
      const end = today()
      const d = new Date()
      d.setDate(d.getDate() - 6)
      const start = formatDateToString(d)
      return { start, end }
    }
  },
  {
    labelKey: 'dates.last14Days',
    value: '14days',
    getRange: () => {
      const end = today()
      const d = new Date()
      d.setDate(d.getDate() - 13)
      const start = formatDateToString(d)
      return { start, end }
    }
  },
  {
    labelKey: 'dates.last30Days',
    value: '30days',
    getRange: () => {
      const end = today()
      const d = new Date()
      d.setDate(d.getDate() - 29)
      const start = formatDateToString(d)
      return { start, end }
    }
  },
  {
    labelKey: 'dates.thisMonth',
    value: 'thisMonth',
    getRange: () => {
      const now = new Date()
      const start = formatDateToString(new Date(now.getFullYear(), now.getMonth(), 1))
      return { start, end: today() }
    }
  },
  {
    labelKey: 'dates.lastMonth',
    value: 'lastMonth',
    getRange: () => {
      const now = new Date()
      const start = formatDateToString(new Date(now.getFullYear(), now.getMonth() - 1, 1))
      const end = formatDateToString(new Date(now.getFullYear(), now.getMonth(), 0))
      return { start, end }
    }
  }
]

const getPresetRange = (preset: DatePreset) => {
  if (!props.withTime) return preset.getRange()
  if (preset.value === 'last24Hours') return getLast24HoursRange()
  const range = preset.getRange()
  return { start: toDateTimeInput(range.start), end: toDateTimeInput(range.end, true) }
}

const displayValue = computed(() => {
  if (activePreset.value) {
    const preset = presets.find((p) => p.value === activePreset.value)
    if (preset) return t(preset.labelKey)
  }

  if (localStartDate.value && localEndDate.value) {
    if (localStartDate.value === localEndDate.value) {
      return formatDate(localStartDate.value)
    }
    return `${formatDate(localStartDate.value)} - ${formatDate(localEndDate.value)}`
  }

  return t('dates.selectDateRange')
})

const formatDate = (dateStr: string): string => {
  if (props.withTime) {
    const date = parseRangeBoundary(dateStr)
    return date ? formatLocalDateTime(date).replace('T', ' ') : dateStr
  }
  const date = new Date(dateStr + 'T00:00:00')
  const dateLocale = locale.value === 'zh' ? 'zh-CN' : 'en-US'
  return date.toLocaleDateString(dateLocale, { month: 'short', day: 'numeric' })
}

const isPresetActive = (preset: DatePreset): boolean => {
  return activePreset.value === preset.value
}

const selectPreset = (preset: DatePreset) => {
  const range = getPresetRange(preset)
  localStartDate.value = range.start
  localEndDate.value = range.end
  activePreset.value = preset.value
}

const onDateChange = () => {
  // 同步判断当前日期是否命中预设范围。
  activePreset.value = null
  if (appliedPreset?.start === localStartDate.value && appliedPreset?.end === localEndDate.value) {
    activePreset.value = appliedPreset.value
    return
  }
  for (const preset of presets) {
    const range = getPresetRange(preset)
    if (range.start === localStartDate.value && range.end === localEndDate.value) {
      activePreset.value = preset.value
      break
    }
  }
}

const toggle = () => {
  isOpen.value = !isOpen.value
}

const updateTriggerRect = () => {
  if (containerRef.value) {
    triggerRect.value = containerRef.value.getBoundingClientRect()
  }
}

const updateDropdownPosition = (dropdownHeight = 260) => {
  if (!triggerRect.value) return

  const spaceBelow = window.innerHeight - triggerRect.value.bottom
  const spaceAbove = triggerRect.value.top
  dropdownPosition.value = spaceBelow < dropdownHeight && spaceAbove > dropdownHeight ? 'top' : 'bottom'
}

const calculateDropdownPosition = () => {
  updateTriggerRect()
  updateDropdownPosition()

  nextTick(() => {
    if (!dropdownRef.value || !triggerRect.value) return

    const dropdownHeight = dropdownRef.value.offsetHeight || 260
    updateDropdownPosition(dropdownHeight)
  })
}

const apply = () => {
  if (!rangeValid.value) return
  localStartDate.value = inputValue(localStartDate.value)
  localEndDate.value = inputValue(localEndDate.value, true)
  appliedPreset = { start: localStartDate.value, end: localEndDate.value, value: activePreset.value }
  emit('update:startDate', localStartDate.value)
  emit('update:endDate', localEndDate.value)
  emit('change', {
    startDate: localStartDate.value,
    endDate: localEndDate.value,
    preset: activePreset.value
  })
  isOpen.value = false
}

const handleClickOutside = (event: MouseEvent) => {
  const target = event.target as HTMLElement
  const isInTrigger = containerRef.value?.contains(target)
  const isInDropdown = !!target.closest(`.${instanceId}`)

  if (!isInTrigger && !isInDropdown) {
    isOpen.value = false
  }
}

const handleEscape = (event: KeyboardEvent) => {
  if (event.key === 'Escape' && isOpen.value) {
    isOpen.value = false
  }
}

// 关闭时恢复已应用的范围，同时等待父组件处理应用事件。
watch(isOpen, (open) => {
  if (open) return
  localStartDate.value = inputValue(props.startDate)
  localEndDate.value = inputValue(props.endDate, true)
  onDateChange()
}, { flush: 'post' })

// Sync local state with props
watch(
  () => props.startDate,
  (val) => {
    localStartDate.value = inputValue(val)
    onDateChange()
  }
)

watch(
  () => props.endDate,
  (val) => {
    localEndDate.value = inputValue(val, true)
    onDateChange()
  }
)

watch(isOpen, (open) => {
  if (open) {
    calculateDropdownPosition()
    window.addEventListener('scroll', updateTriggerRect, { capture: true, passive: true })
    window.addEventListener('resize', calculateDropdownPosition)
  } else {
    window.removeEventListener('scroll', updateTriggerRect, { capture: true })
    window.removeEventListener('resize', calculateDropdownPosition)
  }
})

onMounted(() => {
  document.addEventListener('click', handleClickOutside)
  document.addEventListener('keydown', handleEscape)
  // 初始化当前预设识别。
  onDateChange()
  appliedPreset = { start: localStartDate.value, end: localEndDate.value, value: activePreset.value }
})

onUnmounted(() => {
  document.removeEventListener('click', handleClickOutside)
  document.removeEventListener('keydown', handleEscape)
  window.removeEventListener('scroll', updateTriggerRect, { capture: true })
  window.removeEventListener('resize', calculateDropdownPosition)
})
</script>

<style scoped>
.date-picker-trigger {
  @apply flex max-w-full items-center gap-2;
  @apply rounded-lg px-3 py-2 text-sm;
  @apply bg-white dark:bg-dark-800;
  @apply border border-gray-200 dark:border-dark-600;
  @apply text-gray-700 dark:text-gray-300;
  @apply transition-all duration-200;
  @apply focus:border-primary-500 focus:outline-none focus:ring-2 focus:ring-primary-500/30;
  @apply hover:border-gray-300 dark:hover:border-dark-500;
  @apply cursor-pointer;
}

.date-picker-trigger-open {
  @apply border-primary-500 ring-2 ring-primary-500/30;
}

.date-picker-icon {
  @apply text-gray-400 dark:text-dark-400;
}

.date-picker-value {
  @apply min-w-0 break-words text-left font-medium;
}

.date-picker-chevron {
  @apply text-gray-400 dark:text-dark-400;
}

.date-picker-dropdown {
  @apply bg-white dark:bg-dark-800;
  @apply rounded-xl;
  @apply border border-gray-200 dark:border-dark-700;
  @apply shadow-lg shadow-black/10 dark:shadow-black/30;
  @apply overflow-hidden;
}

.date-picker-presets {
  @apply grid grid-cols-2 gap-1 p-2;
}

.date-picker-preset {
  @apply rounded-md px-3 py-1.5 text-xs font-medium;
  @apply text-gray-600 dark:text-gray-400;
  @apply hover:bg-gray-100 dark:hover:bg-dark-700;
  @apply transition-colors duration-150;
}

.date-picker-preset-active {
  @apply bg-primary-100 dark:bg-primary-900/30;
  @apply text-primary-700 dark:text-primary-300;
}

.date-picker-divider {
  @apply border-t border-gray-100 dark:border-dark-700;
}

.date-picker-custom {
  @apply flex items-end gap-2 p-3;
}

.date-picker-custom-time {
  @apply grid grid-cols-1 gap-3;
}

.date-picker-field {
  @apply min-w-0 flex-1;
}

.date-picker-label {
  @apply mb-1 block text-xs font-medium text-gray-500 dark:text-gray-400;
}

.date-picker-input {
  @apply w-full rounded-md px-2 py-1.5 text-sm;
  @apply bg-gray-50 dark:bg-dark-700;
  @apply border border-gray-200 dark:border-dark-600;
  @apply text-gray-900 dark:text-gray-100;
  @apply focus:border-primary-500 focus:outline-none focus:ring-2 focus:ring-primary-500/30;
}

.date-picker-input::-webkit-calendar-picker-indicator {
  @apply cursor-pointer opacity-60 hover:opacity-100;
  filter: invert(0.5);
}

.dark .date-picker-input::-webkit-calendar-picker-indicator {
  filter: none;
}

.date-picker-separator {
  @apply flex items-center justify-center pb-1;
}

.date-picker-actions {
  @apply flex justify-end p-2 pt-0;
}

.date-picker-apply {
  @apply rounded-lg px-4 py-1.5 text-sm font-medium;
  @apply bg-primary-600 text-white;
  @apply hover:bg-primary-700;
  @apply transition-colors duration-150;
  @apply disabled:cursor-not-allowed disabled:opacity-50;
}

/* 下拉动画 */
.date-picker-dropdown-enter-active,
.date-picker-dropdown-leave-active {
  transition: all 0.2s ease;
}

.date-picker-dropdown-enter-from,
.date-picker-dropdown-leave-to {
  opacity: 0;
  transform: translateY(-8px);
}
</style>
