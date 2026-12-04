<script setup lang="ts">
import { reactive, ref } from 'vue'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FieldGroup } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { errorText } from '../api/errors'
import { useAuth } from '../composables/useAuth'
import { t } from '../i18n'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import PasswordInput from './PasswordInput.vue'

/**
 * 账号还是默认凭据（admin/admin）时的必改窗口：关不掉（Esc、点遮罩都没用），改掉用户名和密码才消失；
 * 后端在此之前把其余接口都拒绝了，所以这里只是把必须做的事摆在面前。想先离开只能退出登录。
 */
defineEmits<{ logout: [] }>()

const MIN_PASSWORD = 8
type Field = 'username' | 'newPassword' | 'confirmPassword'

const { username, updateAccount } = useAuth()
const form = reactive({ username: '', newPassword: '', confirmPassword: '' })
const loading = ref(false)
const error = ref('')
const fieldError = ref<Partial<Record<Field, string>>>({})

function validate(): { field: Field; message: string } | undefined {
  const name = form.username.trim()
  if (!name) return { field: 'username', message: t('account.usernameEmpty') }
  if (name === username.value) return { field: 'username', message: t('account.force.sameUsername') }
  if (form.newPassword.length < MIN_PASSWORD) return { field: 'newPassword', message: t('account.passwordShort', { n: MIN_PASSWORD }) }
  if (form.newPassword !== form.confirmPassword) return { field: 'confirmPassword', message: t('account.passwordMismatch') }
  return undefined
}

async function submit() {
  error.value = ''
  fieldError.value = {}
  const problem = validate()
  if (problem) {
    fieldError.value = { [problem.field]: problem.message }
    return
  }
  loading.value = true
  try {
    await updateAccount({ username: form.username.trim(), new_password: form.newPassword })
  } catch (e) {
    error.value = errorText(e)
  } finally {
    loading.value = false
  }
}
</script>

<template>
  <!-- open 恒为 true、不接 update:open：关闭的请求（Esc、点遮罩）都被忽略 -->
  <Dialog :open="true">
    <DialogContent class="sm:max-w-md" :show-close-button="false" @interact-outside.prevent @escape-key-down.prevent>
      <DialogHeader>
        <DialogTitle>{{ t('account.force.title') }}</DialogTitle>
        <DialogDescription>{{ t('account.force.description') }}</DialogDescription>
      </DialogHeader>
      <form @submit.prevent="submit">
        <FieldGroup>
          <Notice v-if="error" tone="error">{{ error }}</Notice>
          <FormField v-slot="{ id, invalid, describedby }" :label="t('account.force.newUsername')" :error="fieldError.username">
            <Input :id="id" v-model="form.username" autocomplete="username" :disabled="loading" :aria-invalid="invalid" :aria-describedby="describedby" />
          </FormField>
          <FormField
            v-slot="{ id, invalid, describedby }"
            :label="t('account.force.newPassword')"
            :description="t('account.force.passwordHint', { n: MIN_PASSWORD })"
            :error="fieldError.newPassword"
          >
            <PasswordInput :id="id" v-model="form.newPassword" autocomplete="new-password" :disabled="loading" :aria-invalid="invalid" :aria-describedby="describedby" />
          </FormField>
          <FormField v-slot="{ id, invalid, describedby }" :label="t('account.confirmPassword')" :error="fieldError.confirmPassword">
            <PasswordInput :id="id" v-model="form.confirmPassword" autocomplete="new-password" :disabled="loading" :aria-invalid="invalid" :aria-describedby="describedby" />
          </FormField>
          <div class="flex justify-end gap-2">
            <Button type="button" variant="ghost" :disabled="loading" @click="$emit('logout')">{{ t('nav.logout') }}</Button>
            <Button type="submit" :disabled="loading">
              <Spinner v-if="loading" data-icon="inline-start" />
              {{ t('common.save') }}
            </Button>
          </div>
        </FieldGroup>
      </form>
    </DialogContent>
  </Dialog>
</template>
