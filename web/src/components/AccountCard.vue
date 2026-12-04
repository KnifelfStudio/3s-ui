<script setup lang="ts">
import { computed, reactive, ref, watchEffect } from 'vue'
import { Button } from '@/components/ui/button'
import { FieldGroup } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { errorText } from '../api/errors'
import FormField from './FormField.vue'
import Notice from './Notice.vue'
import PasswordInput from './PasswordInput.vue'
import SectionCard from './SectionCard.vue'
import { useAuth } from '../composables/useAuth'
import { t } from '../i18n'

const MIN_PASSWORD = 8

type Field = 'username' | 'newPassword' | 'confirmPassword'

const { username, updateAccount } = useAuth()

const form = reactive({ username: '', newPassword: '', confirmPassword: '' })
watchEffect(() => {
  // 用户名在保存后会变，表单跟着更新；输入过程中 username 不会变，不会覆盖用户正在改的内容。
  form.username = username.value ?? ''
})

const loading = ref(false)
/** 整张表单的问题：服务端的错误，以及「没有需要修改的内容」这种不属于哪个输入框的校验。 */
const error = ref('')
/** 客户端校验的问题挂在对应的输入框上。 */
const fieldError = ref<Partial<Record<Field, string>>>({})
const saved = ref(false)

const usernameChanged = computed(() => form.username.trim() !== '' && form.username.trim() !== username.value)

/** 客户端校验，返回第一个问题（field 缺省表示不属于哪个输入框）；没有问题返回 undefined。后端会再校验一遍。 */
function validate(): { field?: Field; message: string } | undefined {
  if (!form.username.trim()) return { field: 'username', message: t('account.usernameEmpty') }
  if (!usernameChanged.value && !form.newPassword) return { message: t('account.nothingChanged') }
  if (form.newPassword && form.newPassword.length < MIN_PASSWORD) return { field: 'newPassword', message: t('account.passwordShort', { n: MIN_PASSWORD }) }
  if (form.newPassword !== form.confirmPassword) return { field: 'confirmPassword', message: t('account.passwordMismatch') }
  return undefined
}

async function submit() {
  saved.value = false
  error.value = ''
  fieldError.value = {}
  const problem = validate()
  if (problem) {
    if (problem.field) fieldError.value = { [problem.field]: problem.message }
    else error.value = problem.message
    return
  }

  loading.value = true
  try {
    await updateAccount({
      username: usernameChanged.value ? form.username.trim() : undefined,
      new_password: form.newPassword || undefined,
    })
    saved.value = true
    form.newPassword = form.confirmPassword = ''
  } catch (e) {
    error.value = errorText(e)
  } finally {
    loading.value = false
  }
}
</script>

<template>
  <SectionCard :title="t('account.title')">
    <form @submit.prevent="submit">
      <FieldGroup>
        <Notice v-if="saved" tone="success">{{ t('account.saved') }}</Notice>
        <Notice v-if="error" tone="error">{{ error }}</Notice>

        <FormField v-slot="{ id, invalid, describedby }" :label="t('account.username')" :error="fieldError.username">
          <Input :id="id" v-model="form.username" autocomplete="username" :disabled="loading" :aria-invalid="invalid" :aria-describedby="describedby" />
        </FormField>
        <FormField
          v-slot="{ id, invalid, describedby }"
          :label="t('account.newPassword')"
          :description="t('account.newPasswordHint', { n: MIN_PASSWORD })"
          :error="fieldError.newPassword"
        >
          <PasswordInput :id="id" v-model="form.newPassword" autocomplete="new-password" :disabled="loading" :aria-invalid="invalid" :aria-describedby="describedby" />
        </FormField>
        <FormField v-slot="{ id, invalid, describedby }" :label="t('account.confirmPassword')" :error="fieldError.confirmPassword">
          <PasswordInput :id="id" v-model="form.confirmPassword" autocomplete="new-password" :disabled="loading" :aria-invalid="invalid" :aria-describedby="describedby" />
        </FormField>
        <div class="flex justify-end">
          <Button type="submit" :disabled="loading">
            <Spinner v-if="loading" data-icon="inline-start" />
            {{ t('common.save') }}
          </Button>
        </div>
      </FieldGroup>
    </form>
  </SectionCard>
</template>
