<script setup lang="ts">
import { nextTick, onMounted, reactive, ref, useId } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { getLoginOptions } from '../api/auth'
import { ApiError } from '../api/client'
import { errorText } from '../api/errors'
import FormField from '../components/FormField.vue'
import NetworkBackdrop from '../components/NetworkBackdrop.vue'
import LocaleMenu from '../components/LocaleMenu.vue'
import Notice from '../components/Notice.vue'
import PasswordInput from '../components/PasswordInput.vue'
import ThemeToggle from '../components/ThemeToggle.vue'
import TurnstileWidget from '../components/TurnstileWidget.vue'
import { Button } from '@/components/ui/button'
import { ShieldCheck } from '@lucide/vue'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { FieldGroup } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { useAuth } from '../composables/useAuth'
import { t } from '../i18n'

const route = useRoute()
const router = useRouter()
const { login } = useAuth()

const form = reactive({ username: '', password: '', code: '' })
// Input 是组件，模板引用拿到的是实例；要聚焦的是它的根元素 input。
const usernameInput = ref<{ $el: HTMLInputElement } | null>(null)
/** 服务端答复 totp_required 之后为 true：该账号开启了两步验证，需要再输入验证码。 */
const needCode = ref(false)
const codeInput = ref<{ $el: HTMLInputElement } | null>(null)
const loading = ref(false)
const error = ref('')
const errorId = useId()
/** 错误针对哪些输入框：密码已被接受后的验证码错误只针对验证码，其余都是账号或密码不对。 */
const errorOn = ref<'credentials' | 'code'>('credentials')

/** 出错时把对应的输入框标成无效并指向错误提示（读屏器聚焦到框里就会读出原因）；没错误或错误不针对它时什么也不加。 */
const errorAttrs = (field: 'credentials' | 'code') => (error.value && errorOn.value === field ? { 'aria-invalid': true, 'aria-describedby': errorId } : {})

/** 开启了人机验证时是 Turnstile 的站点密钥，否则为空串。 */
const siteKey = ref('')
const turnstileToken = ref('')
const turnstile = ref<InstanceType<typeof TurnstileWidget> | null>(null)
/** 登录选项还没取回来之前不让提交：否则开着人机验证的面板会在组件出现之前收到一次不带令牌的登录。 */
const optionsReady = ref(false)

// 进入页面就把光标放在用户名上。
onMounted(() => {
  usernameInput.value?.$el.focus()
  getLoginOptions()
    .then((o) => (siteKey.value = o.turnstile_site_key))
    .catch(() => {}) // 取不到就当没开启：真开着的话，提交时后端会说明要先过人机验证
    .finally(() => (optionsReady.value = true))
})

/** 只接受站内路径，避免登录页被用作开放重定向。 */
function redirectTarget(): string {
  const r = route.query.redirect
  return typeof r === 'string' && r.startsWith('/') && !r.startsWith('//') ? r : '/'
}

async function submit() {
  loading.value = true
  error.value = ''
  errorOn.value = 'credentials'
  try {
    await login(form.username, form.password, needCode.value ? form.code : undefined, turnstileToken.value || undefined)
    await router.replace(redirectTarget())
  } catch (e) {
    if (e instanceof ApiError && e.code === 'totp_required') {
      // 密码已被接受：保留它，显示验证码输入框，用户填完直接再提交一次。
      needCode.value = true
    } else if (needCode.value && e instanceof ApiError && e.code === 'invalid_credentials') {
      // 密码刚刚才被接受过，所以多半是验证码不对（服务端不透露是哪个因素错了）。
      error.value = t('login.badCode')
      errorOn.value = 'code'
      form.code = ''
    } else {
      error.value = errorText(e)
      form.password = ''
      form.code = ''
      needCode.value = false
    }
  } finally {
    loading.value = false
    turnstile.value?.reset() // 令牌用过一次就作废，下一次尝试要换新的
  }
  // 提交时输入框被禁用而失焦；出现或清空验证码输入框后把光标放回去，免得用户再点一次。
  if (needCode.value) {
    await nextTick()
    codeInput.value?.$el.focus()
  }
}
</script>

<template>
  <div class="relative flex min-h-dvh items-center justify-center overflow-hidden bg-background p-4">
    <!-- 背景：节点网络（画布）、边缘暗角把视线收向中间、卡片后面一团缓缓呼吸的光让玻璃有东西可透；aria-hidden 让读屏器跳过 -->
    <div aria-hidden="true" class="pointer-events-none absolute inset-0">
      <NetworkBackdrop />
      <div class="absolute inset-0 bg-[radial-gradient(ellipse_at_center,transparent_40%,var(--background)_105%)]" />
      <div class="absolute top-1/2 left-1/2 size-[40rem] -translate-1/2 rounded-full bg-aurora-a opacity-25 blur-[120px] dark:opacity-30">
        <div class="size-full rounded-full bg-aurora-b motion-safe:animate-[breathe_8s_ease-in-out_infinite]" />
      </div>
    </div>

    <div class="absolute top-2 right-4 z-10 flex items-center gap-1">
      <LocaleMenu />
      <ThemeToggle />
    </div>

    <!-- 毛玻璃：半透明底加模糊加提亮饱和，顶边一道内高光；边框用白色低透明度，暗亮两套主题都不刺眼 -->
    <Card class="relative w-full max-w-sm gap-5 border-foreground/10 bg-card/40 py-8 shadow-[0_24px_80px_-12px_oklch(0_0_0/45%),inset_0_1px_0_0_oklch(1_0_0/14%)] backdrop-blur-2xl backdrop-saturate-150 motion-safe:animate-in motion-safe:fade-in-0 motion-safe:slide-in-from-bottom-4 motion-safe:duration-700">
      <div aria-hidden="true" class="beam-border motion-reduce:hidden" />
      <CardHeader class="justify-items-center gap-1.5 text-center">
        <div class="relative mb-3 flex size-14 items-center justify-center rounded-2xl bg-gradient-to-br from-aurora-a to-aurora-b text-white shadow-[0_8px_32px_-4px_var(--aurora-a),inset_0_1px_0_0_oklch(1_0_0/30%)]">
          <ShieldCheck class="size-7" aria-hidden="true" />
        </div>
        <!-- CardTitle 是 div（沿用卡片标题的样式）；页面要有 h1，用 role 表达 -->
        <CardTitle role="heading" aria-level="1" class="text-2xl font-semibold tracking-tight">{{ t('login.title') }}</CardTitle>
        <CardDescription>{{ t('login.subtitle') }}</CardDescription>
      </CardHeader>
      <CardContent>
        <form @submit.prevent="submit">
          <FieldGroup>
            <Notice v-if="error" :id="errorId" tone="error">{{ error }}</Notice>
            <FormField v-slot="{ id }" :label="t('common.username')">
              <Input :id="id" ref="usernameInput" v-model="form.username" autocomplete="username" :disabled="loading" v-bind="errorAttrs('credentials')" />
            </FormField>
            <FormField v-slot="{ id }" :label="t('common.password')">
              <PasswordInput :id="id" v-model="form.password" autocomplete="current-password" :disabled="loading" v-bind="errorAttrs('credentials')" />
            </FormField>
            <template v-if="needCode">
              <Notice tone="info">{{ t('login.totpPrompt') }}</Notice>
              <FormField v-slot="{ id }" :label="t('common.code')">
                <Input :id="id" ref="codeInput" v-model="form.code" inputmode="numeric" autocomplete="one-time-code" maxlength="7" :disabled="loading" v-bind="errorAttrs('code')" />
              </FormField>
            </template>
            <TurnstileWidget v-if="siteKey" ref="turnstile" v-model="turnstileToken" :site-key="siteKey" />
            <!-- bg-clip-border：官方按钮的底色只铺到内边距框，透明的 1px 边框让满宽按钮看起来比旁边带边框的输入框窄 1px -->
            <Button type="submit" class="w-full bg-clip-border" :disabled="loading || !optionsReady || !form.username || !form.password || (needCode && !form.code) || (!!siteKey && !turnstileToken)">
              <Spinner v-if="loading" data-icon="inline-start" />
              {{ t('login.submit') }}
            </Button>
          </FieldGroup>
        </form>
      </CardContent>
    </Card>
  </div>
</template>
