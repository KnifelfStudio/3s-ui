<script setup lang="ts">
import { RefreshCw } from '@lucide/vue'
import { computed, ref, useId } from 'vue'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import type { HealthReport } from '../api/health'
import type { Inbound } from '../api/inbounds'
import { t } from '../i18n'
import { externalCheckCommand, healthDetail, problems, reasonText, summaryText } from '../utils/health'
import { inboundHost } from '../utils/inbounds'
import { formatDateTime } from '../utils/time'
import Notice from './Notice.vue'

const props = defineProps<{
  report: HealthReport | null
  loadError: string
  recheckError: string
  checking: boolean
  /** 设置里的节点地址（外部验证命令里的主机）；没设置时命令里是占位。 */
  nodeHost: string
  /** 各入站自己的节点地址（有就用它，没有用 nodeHost）。 */
  inbounds: Pick<Inbound, 'id' | 'node_address'>[]
}>()
defineEmits<{ recheck: [] }>()

const bad = computed(() => problems(props.report))
const showGuide = ref(false)
const guideId = useId()
const hostOf = (id: number) => inboundHost(props.inbounds.find((i) => i.id === id) ?? {}, props.nodeHost)

// 提示条里的命令：底色取自前景色的浅层，在各种语义色的底上都看得清。
const codeClass = 'rounded bg-foreground/10 px-1 py-0.5 font-mono text-xs break-all'
</script>

<template>
  <div class="flex flex-col gap-4">
    <Notice v-if="loadError" tone="error">{{ loadError }}</Notice>
    <Notice v-if="recheckError" tone="warning">{{ recheckError }}</Notice>

    <!-- 有端口出问题用警示色并作为警报读出；其余（正常、没有结果的原因）是中性的状态提示，读屏用 status。 -->
    <Notice :tone="bad.length ? 'error' : 'info'" :role="bad.length ? 'alert' : 'status'">
      <div class="flex flex-col gap-3">
        <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
          <span v-if="!report">{{ t('health.loading') }}</span>
          <span v-else-if="!report.available">{{ reasonText(report.reason) }}</span>
          <template v-else>
            <span>{{ summaryText(report) }}</span>
            <span v-if="report.checked_at" class="opacity-70">{{ t('health.checkedAt', { time: formatDateTime(report.checked_at) }) }}</span>
          </template>
          <span class="ml-auto flex flex-wrap items-center gap-1">
            <Button type="button" variant="ghost" size="sm" :disabled="checking" @click="$emit('recheck')">
              <Spinner v-if="checking" data-icon="inline-start" />
              <RefreshCw v-else data-icon="inline-start" />
              {{ t('health.recheck') }}
            </Button>
            <Button type="button" variant="ghost" size="sm" :aria-expanded="showGuide" :aria-controls="showGuide ? guideId : undefined" @click="showGuide = !showGuide">
              {{ showGuide ? t('health.collapse') : t('health.howTo') }}
            </Button>
          </span>
        </div>

        <ul v-if="bad.length" class="flex flex-col gap-2">
          <li v-for="i in bad" :key="i.inbound_id">
            <div>{{ t('health.itemTitle', { name: i.name, network: i.network.toUpperCase(), port: i.port }) }}</div>
            <div class="opacity-70">{{ healthDetail(i) }}</div>
          </li>
        </ul>

        <!-- 说明与命令是要读的正文，不跟着警示色走 -->
        <div v-if="showGuide" :id="guideId" class="flex flex-col gap-2 text-sm text-foreground">
          <!-- scope="global"：面板只有全局的 i18n，缺省的 parent 作用域找不到父级，开发模式会报警告 -->
          <i18n-t keypath="health.guideIntro" tag="p" scope="global">
            <template #local><strong>{{ t('health.local') }}</strong></template>
            <template #other><strong>{{ t('health.otherMachine') }}</strong></template>
          </i18n-t>
          <ul class="list-disc pl-6">
            <li v-for="i in (report?.inbounds ?? []).slice(0, 6)" :key="i.inbound_id">
              <i18n-t keypath="health.guideCommand" scope="global">
                <template #name>{{ i.name }}</template>
                <template #command><code :class="codeClass">{{ externalCheckCommand(hostOf(i.inbound_id), i) }}</code></template>
              </i18n-t>
            </li>
            <i18n-t v-if="!report?.inbounds.length" keypath="health.guideGeneric" tag="li" scope="global">
              <template #tcp><code :class="codeClass">{{ t('health.genericCmd') }}</code></template>
              <template #udp><code :class="codeClass">{{ t('health.genericCmdUdp') }}</code></template>
            </i18n-t>
          </ul>
          <ul class="list-disc pl-6">
            <i18n-t keypath="health.tipFirewall" tag="li" scope="global">
              <template #port><strong>{{ t('health.tipPort') }}</strong></template>
            </i18n-t>
            <li>{{ t('health.tipDocker') }}</li>
            <li>{{ t('health.tipCaddy') }}</li>
            <i18n-t keypath="health.tipUdp" tag="li" scope="global">
              <template #cmd><code :class="codeClass">nc -zuv</code></template>
            </i18n-t>
          </ul>
        </div>
      </div>
    </Notice>
  </div>
</template>
