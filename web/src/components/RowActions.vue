<script setup lang="ts">
import { Pencil, Share2, Trash2 } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { t } from '../i18n'
import { dangerGhostClass } from '../utils/tone'
import EnableSwitch from './EnableSwitch.vue'

/**
 * 列表行右侧的操作：启停开关，可选的分享，编辑，删除，末尾是 extra 插槽（如"更多"下拉）。入站与用户列表共用。
 * 表格里开关单独占一列时 withSwitch 设为 false；手机的单列列表仍把开关放在这一排。
 */
withDefaults(
  defineProps<{
    name: string
    enabled: boolean
    /** 这一行正在执行操作（开关转圈）。 */
    loading: boolean
    /** 有操作在进行时整排禁用。 */
    disabled: boolean
    share?: boolean
    withSwitch?: boolean
    /** 没有可编辑的内容（如订阅规则只能改去向，在行内改）时设为 false，不显示编辑按钮。 */
    withEdit?: boolean
  }>(),
  { withSwitch: true, withEdit: true },
)
defineEmits<{ toggle: [enabled: boolean]; share: []; edit: []; delete: [] }>()
</script>

<template>
  <div class="flex items-center gap-1">
    <!-- mr-2：官方 Switch 用 ::after 把点击区向两侧外扩 12px，只靠 gap-1 隔开的话会盖住右边图标按钮的左 8px（点图标变成点开关）；gap 4px + 8px 刚好让出 12px。 -->
    <EnableSwitch v-if="withSwitch" class="mr-2" :name="name" :enabled="enabled" :loading="loading" :disabled="disabled" @toggle="$emit('toggle', $event)" />
    <Button v-if="share" type="button" variant="ghost" size="icon-sm" :disabled="disabled" :aria-label="t('users.shareName', { name })" :title="t('users.shareName', { name })" @click="$emit('share')">
      <Share2 />
    </Button>
    <Button v-if="withEdit" type="button" variant="ghost" size="icon-sm" :disabled="disabled" :aria-label="t('inbounds.editName', { name })" :title="t('inbounds.editName', { name })" @click="$emit('edit')">
      <Pencil />
    </Button>
    <Button
      type="button"
      variant="ghost"
      size="icon-sm"
      :class="dangerGhostClass"
      :disabled="disabled"
      :aria-label="t('inbounds.deleteName', { name })"
      :title="t('inbounds.deleteName', { name })"
      @click="$emit('delete')"
    >
      <Trash2 />
    </Button>
    <slot name="extra" />
  </div>
</template>
