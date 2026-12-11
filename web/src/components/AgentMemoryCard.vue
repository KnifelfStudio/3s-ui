<script setup lang="ts">
import { computed, ref } from 'vue'
import { Button } from '@/components/ui/button'
import * as api from '../api/agent'
import { ApiError } from '../api/client'
import { errorText } from '../api/errors'
import { useAgentSettings } from '../composables/useAgentSettings'
import { currentLocale, t } from '../i18n'
import ConfirmDeleteDialog from './ConfirmDeleteDialog.vue'
import Notice from './Notice.vue'
import SavedTextCard from './SavedTextCard.vue'
import SwitchField from './SwitchField.vue'

// 开关与 AI 设置是同一份状态（由上面的 AgentCard 读取）。
const { status, setMemory } = useAgentSettings()

const memory = ref<api.AgentMemory | null>(null)
async function keep(request: Promise<api.AgentMemory>) {
  memory.value = await request
  return memory.value.text
}
const load = () => keep(api.getMemory())
// 对话就在这页旁边，随时可能记下新的一条：保存带上改之前的内容，变过了就不盖，让人选择载入最新的。
const stale = ref(false)
async function save(text: string) {
  try {
    return await keep(api.saveMemory(memory.value?.text ?? '', text))
  } catch (e) {
    stale.value = e instanceof ApiError && e.code === 'memory_changed'
    throw e
  }
}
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

// 换个 key 重建文本卡片，让它重新读一遍（没保存的改动随之丢掉）。
const version = ref(0)
function reload() {
  stale.value = false
  version.value++
}
const restoreOpen = ref(false)
async function restore() {
  await api.restoreMemory()
  reload()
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
      <Button v-if="stale" type="button" variant="outline" @click="reload">{{ t('agent.memory.reload') }}</Button>
      <Button type="button" variant="outline" :disabled="!memory?.can_restore" @click="restoreOpen = true">{{ t('agent.memory.restore') }}</Button>
    </template>
  </SavedTextCard>

  <ConfirmDeleteDialog :open="restoreOpen" :title="t('agent.memory.restoreTitle')" :action="t('agent.memory.restore')" :confirm="restore" @close="restoreOpen = false">
    {{ t('agent.memory.restoreHelp') }}
  </ConfirmDeleteDialog>
</template>
