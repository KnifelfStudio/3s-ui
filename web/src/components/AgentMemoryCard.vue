<script setup lang="ts">
import { computed, ref } from 'vue'
import { Button } from '@/components/ui/button'
import * as api from '../api/agent'
import { errorText } from '../api/errors'
import { useAgentSettings } from '../composables/useAgentSettings'
import { currentLocale, t } from '../i18n'
import ConfirmDeleteDialog from './ConfirmDeleteDialog.vue'
import Notice from './Notice.vue'
import SavedTextCard from './SavedTextCard.vue'
import SwitchField from './SwitchField.vue'

// 开关与 AI 设置是同一份状态（由上面的 AgentCard 读取）。
// ponytail: 开着这个页面时对话里新记的条目不会刷出来，这时保存会盖掉它；要紧的话让保存带上改之前的原文，由后端查冲突。
const { status, setMemory } = useAgentSettings()

const memory = ref<api.AgentMemory | null>(null)
async function keep(request: Promise<api.AgentMemory>) {
  memory.value = await request
  return memory.value.text
}
const load = () => keep(api.getMemory())
const save = (text: string) => keep(api.saveMemory(text))
const tidiedAt = computed(() => (memory.value?.tidied_at ? new Date(memory.value.tidied_at).toLocaleString(currentLocale()) : ''))

const switching = ref(false)
const error = ref('')
async function toggle(on: boolean) {
  switching.value = true
  error.value = ''
  try {
    await setMemory(on)
  } catch (e) {
    error.value = errorText(e)
  } finally {
    switching.value = false
  }
}

// 恢复后换个 key 重建文本卡片，让它重新读一遍。
const version = ref(0)
const restoreOpen = ref(false)
async function restore() {
  await api.restoreMemory()
  version.value++
}
</script>

<template>
  <SavedTextCard
    :key="version"
    :title="t('agent.memory.title')"
    :intro="[t('agent.memory.help'), t('agent.memory.limits')]"
    :label="t('agent.memory.label')"
    :placeholder="t('agent.memory.placeholder')"
    :saved="t('agent.memory.saved')"
    :load="load"
    :save="save"
  >
    <template #top>
      <Notice v-if="error" tone="error">{{ error }}</Notice>
      <SwitchField
        :label="t('agent.memory.enable')"
        :description="t('agent.memory.enableHint')"
        :model-value="!!status?.memory"
        :disabled="!status || switching"
        @update:model-value="toggle"
      />
      <p v-if="tidiedAt" class="text-muted-foreground text-sm">{{ t('agent.memory.tidiedAt', { time: tidiedAt }) }}</p>
    </template>
    <template #actions>
      <Button type="button" variant="outline" :disabled="!memory?.can_restore" @click="restoreOpen = true">{{ t('agent.memory.restore') }}</Button>
    </template>
  </SavedTextCard>

  <ConfirmDeleteDialog :open="restoreOpen" :title="t('agent.memory.restoreTitle')" :action="t('agent.memory.restore')" :confirm="restore" @close="restoreOpen = false">
    {{ t('agent.memory.restoreHelp') }}
  </ConfirmDeleteDialog>
</template>
