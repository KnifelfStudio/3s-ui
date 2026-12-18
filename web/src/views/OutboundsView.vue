<script setup lang="ts">
import { Cloud, Plus, Search, X } from '@lucide/vue'
import { computed, ref } from 'vue'
import { Button } from '@/components/ui/button'
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from '@/components/ui/input-group'
import { Skeleton } from '@/components/ui/skeleton'
import type { Outbound, OutboundInput } from '../api/outbounds'
import ConfirmDeleteDialog from '../components/ConfirmDeleteDialog.vue'
import CoreNotInstalledAlert from '../components/CoreNotInstalledAlert.vue'
import Notice from '../components/Notice.vue'
import SectionCard from '../components/SectionCard.vue'
import SwitchField from '../components/SwitchField.vue'
import TagTable from '../components/TagTable.vue'
import TypedFormDialog from '../components/TypedFormDialog.vue'
import WarpDialog from '../components/WarpDialog.vue'
import { useOutbounds } from '../composables/useOutbounds'
import { t } from '../i18n'
import { outboundRows, outboundUsedBy, refCandidates, type Draft, type FormField, type TypedInput } from '../utils/outbounds'
import { filterTagRows } from '../utils/routing'

const { outbounds, catalog, refs, loaded, loadError, load, create, registerWarp, update, remove } = useOutbounds()
void load()

const dialogOpen = ref(false)
const warpOpen = ref(false)
const editing = ref<Outbound | null>(null)

// 新建 Tor 出站时缺省顺手建好 .onion 的规则；每次打开都重新勾上。
const onionRule = ref(true)
function openCreate() {
  onionRule.value = true
  editing.value = null
  dialogOpen.value = true
}
function openEdit(o: Outbound) {
  editing.value = o
  dialogOpen.value = true
}
async function save(input: TypedInput, id: number | null) {
  const o = input as OutboundInput
  if (id === null) await create(o, o.type === 'tor' && onionRule.value)
  else await update(id, o)
}
const candidates = (f: FormField, d: Draft<string>) => refCandidates(f, d as Draft, outbounds.value, catalog.value.builtin, editing.value?.id ?? null)
const usedBy = (tag: string) => outboundUsedBy(tag, refs.value)
const editingUsedBy = computed(() => (editing.value ? usedBy(editing.value.tag) : []))

// 内置的与自建的出站排成一列：内置的锁住、没有操作。搜索在前端对整份列表做。
const query = ref('')
const rows = computed(() => filterTagRows(outboundRows(catalog.value.builtin, outbounds.value, catalog.value.types, usedBy), query.value))

// 被引用的删不掉：先按本地数据提示，以服务端的 409 为准（列表可能过时）。
const deleteTarget = ref<Outbound | null>(null)
const deleteWarning = computed(() => {
  const list = deleteTarget.value ? usedBy(deleteTarget.value.tag) : []
  return list.length ? t('outbounds.deleteWarning', { tag: deleteTarget.value?.tag ?? '', list: list.join(t('common.listSep')) }) : ''
})
const confirmDelete = () => remove(deleteTarget.value!.id)
</script>

<template>
  <div class="flex flex-col gap-4 p-4 md:p-6">
    <CoreNotInstalledAlert />
    <p class="text-sm text-muted-foreground">{{ t('outbounds.intro') }}</p>

    <Notice v-if="loadError" tone="error">
      {{ loadError }}
      <template #action>
        <Button type="button" variant="outline" size="sm" @click="load()">{{ t('common.retry') }}</Button>
      </template>
    </Notice>

    <SectionCard v-if="loaded">
      <div class="mb-4 flex flex-wrap items-center gap-x-3 gap-y-2">
        <div class="flex items-center gap-2">
          <Button type="button" @click="openCreate">
            <Plus data-icon="inline-start" />
            {{ t('outbounds.create') }}
          </Button>
          <Button type="button" variant="outline" @click="warpOpen = true">
            <Cloud data-icon="inline-start" />
            {{ t('outbounds.addWarp') }}
          </Button>
        </div>

        <InputGroup class="w-full sm:ml-auto sm:w-56">
          <InputGroupAddon><Search /></InputGroupAddon>
          <InputGroupInput v-model="query" :placeholder="t('outbounds.searchPlaceholder')" :aria-label="t('outbounds.searchPlaceholder')" />
          <InputGroupAddon v-if="query" align="inline-end">
            <InputGroupButton size="icon-xs" :aria-label="t('common.clear')" :title="t('common.clear')" @click="query = ''"><X /></InputGroupButton>
          </InputGroupAddon>
        </InputGroup>
      </div>

      <TagTable v-if="rows.length" :rows="rows" :idle-text="t('outbounds.idle')" @edit="openEdit" @delete="deleteTarget = $event" />
      <p v-else class="text-sm text-muted-foreground">{{ t('outbounds.noMatch') }}</p>
    </SectionCard>
    <div v-else-if="!loadError" class="flex flex-col gap-3">
      <Skeleton v-for="i in 3" :key="i" class="h-5 w-full" />
    </div>
  </div>

  <TypedFormDialog
    v-model="dialogOpen"
    :noun="t('outbounds.noun')"
    :target="editing"
    :catalog="catalog"
    :tag-hint="t('outbounds.tagHint')"
    :candidates="candidates"
    :used-by="editingUsedBy"
    :submit="save"
  >
    <template #extra="{ type, busy }">
      <SwitchField v-if="type === 'tor' && !editing" v-model="onionRule" :label="t('outbounds.onionRule.label')" :description="t('outbounds.onionRule.hint')" :disabled="busy" />
    </template>
  </TypedFormDialog>

  <WarpDialog v-model="warpOpen" :register="registerWarp" :create="create" />

  <ConfirmDeleteDialog :open="deleteTarget !== null" :title="t('outbounds.deleteTitle')" :warning="deleteWarning" :confirm="confirmDelete" @close="deleteTarget = null">
    {{ t('outbounds.deleteText', { tag: deleteTarget?.tag ?? '' }) }}
  </ConfirmDeleteDialog>
</template>
