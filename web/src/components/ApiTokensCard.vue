<script setup lang="ts">
import { Plus, ShieldCheck, Trash2 } from '@lucide/vue'
import { ref, useId } from 'vue'
import { Button } from '@/components/ui/button'
import { FieldGroup } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import type { ApiToken, CreatedApiToken } from '../api/tokens'
import { errorText } from '../api/errors'
import ConfirmDeleteDialog from './ConfirmDeleteDialog.vue'
import CopyButton from './CopyButton.vue'
import FormDialog from './FormDialog.vue'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import SectionCard from './SectionCard.vue'
import { useApiTokens } from '../composables/useApiTokens'
import { formatDateTime } from '../utils/time'
import { dangerGhostClass } from '../utils/tone'
import { t } from '../i18n'

const { tokens, loaded, loadError, load, create, revoke } = useApiTokens()
void load()

const loading = ref(false)
const formId = useId()

// 创建：填备注，创建成功后同一个对话框切换成"只显示一次"的明文。
const createOpen = ref(false)
const note = ref('')
const created = ref<CreatedApiToken | null>(null)
const createError = ref('')

function openCreate() {
  createError.value = ''
  note.value = ''
  created.value = null
  createOpen.value = true
}

async function submitCreate() {
  loading.value = true
  createError.value = ''
  try {
    created.value = await create(note.value)
  } catch (e) {
    createError.value = errorText(e)
  } finally {
    loading.value = false
  }
}

function closeCreate() {
  createOpen.value = false
}

// 明文不能在对话框关了以后还留在响应式状态里。可也不能在关闭的那一刻就清：对话框还要淡出一会儿，
// 标题与表单会先换成「创建」那一步再淡出。所以等明文那一块随对话框内容一起卸载（淡出结束，明文随之离开 DOM）时再清；
// 函数引用在卸载时收到 null（TwoFactorCard 的密钥同理）。
function dropCreatedOnUnmount(block: unknown) {
  if (!block) created.value = null
}

// 对话框自己关（Esc、右上角的关闭钮）也要清掉明文，所以不直接 v-model。
const onCreateOpen = (open: boolean) => open || closeCreate()

// 撤销：确认后立即生效；失败的原因留在确认对话框里。
const revokeTarget = ref<ApiToken | null>(null)

async function confirmRevoke() {
  if (revokeTarget.value) await revoke(revokeTarget.value.id)
}

function describe(tok: ApiToken): string {
  const used = tok.last_used_at ? t('apiTokens.lastUsed', { time: formatDateTime(tok.last_used_at) }) : t('apiTokens.neverUsed')
  return t('apiTokens.describe', { hint: `3sui_…${tok.hint}`, created: formatDateTime(tok.created_at), used })
}
</script>

<template>
  <SectionCard :title="t('apiTokens.title')">
    <template #extra>
      <Button type="button" @click="openCreate">
        <Plus data-icon="inline-start" />
        {{ t('apiTokens.create') }}
      </Button>
    </template>

    <div class="flex flex-col gap-4">
      <div class="flex flex-col gap-1 text-sm text-muted-foreground">
        <!-- scope="global"：面板只有全局的 i18n，缺省的 parent 作用域找不到父级，开发模式会报警告 -->
        <i18n-t keypath="apiTokens.help" tag="p" scope="global">
          <template #header><code>Authorization: Bearer &lt;Token&gt;</code></template>
        </i18n-t>
        <p>{{ t('apiTokens.revokedOnPassword') }}</p>
      </div>
      <Notice v-if="loadError" tone="error">{{ loadError }}</Notice>

      <ul v-if="tokens.length" class="divide-y">
        <li v-for="tok in tokens" :key="tok.id" class="flex items-center gap-3 py-3 first:pt-0 last:pb-0">
          <ShieldCheck class="size-4 shrink-0 text-muted-foreground" />
          <div class="flex min-w-0 flex-1 flex-col gap-0.5">
            <div class="font-medium wrap-anywhere">{{ tok.note || t('apiTokens.noNote') }}</div>
            <div class="text-sm text-muted-foreground wrap-anywhere">{{ describe(tok) }}</div>
          </div>
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            :class="dangerGhostClass"
            :aria-label="t('apiTokens.revokeLabel', { name: tok.note || t('apiTokens.noNoteShort') })"
            :title="t('apiTokens.revokeLabel', { name: tok.note || t('apiTokens.noNoteShort') })"
            @click="revokeTarget = tok"
          >
            <Trash2 />
          </Button>
        </li>
      </ul>
      <p v-else-if="loaded" class="text-sm text-muted-foreground">{{ t('apiTokens.empty') }}</p>
    </div>
  </SectionCard>

  <FormDialog :model-value="createOpen" :title="created ? t('apiTokens.createdTitle') : t('apiTokens.createTitle')" :busy="loading" @update:model-value="onCreateOpen">
    <div v-if="created" :ref="dropCreatedOnUnmount" class="flex flex-col gap-4">
      <Notice tone="warning">{{ t('apiTokens.onlyOnce') }}</Notice>
      <!-- 令牌明文：等宽、可整段选中。 -->
      <code class="block rounded-lg bg-muted p-3 font-mono text-sm wrap-anywhere select-all">{{ created.token }}</code>
      <div><CopyButton :text="created.token" /></div>
    </div>
    <form v-else :id="formId" @submit.prevent="submitCreate">
      <FieldGroup>
        <Notice v-if="createError" tone="error">{{ createError }}</Notice>
        <FormField v-slot="{ id, describedby }" :label="t('apiTokens.note')" :description="t('apiTokens.noteHint')">
          <Input :id="id" v-model="note" maxlength="64" :disabled="loading" :aria-describedby="describedby" />
        </FormField>
      </FieldGroup>
    </form>
    <template #footer>
      <Button v-if="created" type="button" @click="closeCreate">{{ t('apiTokens.savedIt') }}</Button>
      <!-- !createOpen：点「我已保存」后对话框还要淡出一会儿，这时 created 已清空、表单又渲染出来，
           「创建」会落在刚才「我已保存」的位置，多点一下就多创建一个 Token -->
      <template v-else>
        <Button type="button" variant="outline" :disabled="loading || !createOpen" @click="closeCreate">{{ t('common.cancel') }}</Button>
        <Button type="submit" :form="formId" :disabled="loading || !createOpen">
          <Spinner v-if="loading" data-icon="inline-start" />
          {{ t('common.create') }}
        </Button>
      </template>
    </template>
  </FormDialog>

  <ConfirmDeleteDialog
    :open="revokeTarget !== null"
    :title="t('apiTokens.revokeTitle')"
    :action="t('apiTokens.revoke')"
    :confirm="confirmRevoke"
    @close="revokeTarget = null"
  >
    {{ t('apiTokens.revokeText', { name: revokeTarget?.note || `3sui_…${revokeTarget?.hint}` }) }}
  </ConfirmDeleteDialog>
</template>
