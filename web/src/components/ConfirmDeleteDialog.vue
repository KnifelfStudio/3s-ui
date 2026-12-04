<script setup lang="ts">
// 删除确认：出站、路由规则、DNS 服务器、DNS 规则（5.6）共用，在线连接（6.2）的断开也用它（action 换成「断开」）。
// 删除会让核心重启（配置变了），要几秒钟，期间按钮转圈；失败（如还被引用的 409）把原因留在对话框里，成功才关闭。
import { ref, watch } from 'vue'
import { errorText } from '../api/errors'
import { AlertDialog, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { t } from '../i18n'
import Notice from './Notice.vue'

const props = withDefaults(
  defineProps<{
    open: boolean
    title: string
    /** 执行删除。抛出的错误显示在对话框里。 */
    confirm: () => Promise<void>
    /** 按本地数据提前看出的问题（如还被引用），以服务端为准，所以不禁用删除按钮。 */
    warning?: string
    describe?: (err: unknown) => string
    /** 确认按钮上的字，缺省是「删除」。 */
    action?: string
  }>(),
  { warning: '', describe: errorText, action: '' },
)
const emit = defineEmits<{ close: [] }>()

const busy = ref(false)
const error = ref('')
watch(
  () => props.open,
  (open) => {
    if (open) error.value = ''
  },
)

// 取消、Esc 都走这里；请求在途时不关，免得用户以为已经取消、其实删除仍在继续。
function onOpenChange(open: boolean) {
  if (!open && !busy.value) emit('close')
}

async function submit() {
  busy.value = true
  error.value = ''
  try {
    await props.confirm()
    emit('close')
  } catch (e) {
    error.value = props.describe(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AlertDialog :open="open" @update:open="onOpenChange">
    <AlertDialogContent>
      <AlertDialogHeader>
        <AlertDialogTitle>{{ title }}</AlertDialogTitle>
        <AlertDialogDescription><slot /></AlertDialogDescription>
      </AlertDialogHeader>
      <Notice v-if="error" tone="error">{{ error }}</Notice>
      <Notice v-else-if="warning" tone="warning">{{ warning }}</Notice>
      <AlertDialogFooter>
        <AlertDialogCancel :disabled="busy">{{ t('common.cancel') }}</AlertDialogCancel>
        <!-- 不用 AlertDialogAction：它一点就关，而失败时要留在对话框里。 -->
        <Button variant="destructive" :disabled="busy" @click="submit">
          <Spinner v-if="busy" data-icon="inline-start" />
          {{ action || t('common.delete') }}
        </Button>
      </AlertDialogFooter>
    </AlertDialogContent>
  </AlertDialog>
</template>
