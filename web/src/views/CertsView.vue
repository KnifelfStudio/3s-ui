<script setup lang="ts">
import { ArrowLeftRight, ChevronDown, ExternalLink, RefreshCw, Trash2, Upload } from '@lucide/vue'
import { computed, reactive, ref, useId, watch } from 'vue'
import { toast } from 'vue-sonner'
import { ApiError } from '../api/client'
import type { Cert, CertSettings, CertUpload, Challenge } from '../api/certs'
import { errorText } from '../api/errors'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { Field, FieldGroup, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import CertUploadDialog from '../components/CertUploadDialog.vue'
import ConfirmDeleteDialog from '../components/ConfirmDeleteDialog.vue'
import CopyButton from '../components/CopyButton.vue'
import DnsProviderCard from '../components/DnsProviderCard.vue'
import FormField from '../components/FormField.vue'
import Notice from '../components/Notice.vue'
import NumberInput from '../components/NumberInput.vue'
import PageHeader from '../components/PageHeader.vue'
import SectionCard from '../components/SectionCard.vue'
import StatusTag from '../components/StatusTag.vue'
import { useCertSettings } from '../composables/useCertSettings'
import { useCerts } from '../composables/useCerts'
import { useDnsProviders } from '../composables/useDnsProviders'
import { t } from '../i18n'
import {
  acmeReady,
  canRenew,
  certProblem,
  challengeText,
  createErrorText,
  defaultProvider,
  deleteCertErrorText,
  effectiveChallenge,
  EXPIRY_CLASS,
  expiryLevel,
  expiryText,
  isWildcard,
  lastResultText,
  newCertBody,
  renewErrorText,
  renewOutcome,
  sourceLabel,
  statusChip,
} from '../utils/certs'
import { dangerGhostClass } from '../utils/tone'

const { certs, loadError, create, upload, replace, renew, remove } = useCerts()
const { saved, loadError: settingsLoadError, load: loadSettings, save } = useCertSettings()
void loadSettings()
const { providers, loadError: dnsLoadError, load: loadDns, save: saveDns, clear: clearDns } = useDnsProviders()
void loadDns()

const ready = computed(() => !!saved.value && acmeReady(saved.value))

// ---- 申请与删除 ----
const domain = ref('')
// 默认 HTTP-01：最简单，不需要额外配置 DNS 提供商凭据。
const chosenChallenge = ref<Challenge>('http-01')
const challenge = computed(() => effectiveChallenge(domain.value, chosenChallenge.value))
const wildcard = computed(() => isWildcard(domain.value))
// 用户没在下拉里选过就用缺省的那家；下拉只在注册表里不止一家时出现。
const chosenProvider = ref('')
const provider = computed(() => chosenProvider.value || defaultProvider(providers.value ?? []))
const providerConfigured = computed(() => !!providers.value?.find((p) => p.id === provider.value)?.configured)
const providerItems = computed(() => (providers.value ?? []).map((p) => ({ value: p.id, label: p.configured ? p.name : t('certs.providerUnconfigured', { name: p.name }) })))

const creating = ref(false)
const radioId = useId()
// 单选的两项：泛域名只能 DNS-01；申请中整组锁住。
const httpDisabled = computed(() => creating.value || wildcard.value)
const createError = ref('')
const settingsAnchor = ref<HTMLElement | null>(null)
const dnsAnchor = ref<HTMLElement | null>(null)

async function submitCreate() {
  const d = domain.value.trim()
  if (!d) return
  creating.value = true
  createError.value = ''
  try {
    await create(newCertBody(d, chosenChallenge.value, provider.value))
    domain.value = ''
  } catch (e) {
    createError.value = createErrorText(e, d)
    // 设置不全时把用户带到该填的地方；设置可能在别处刚改过，所以以后端的判断为准。
    if (e instanceof ApiError && e.code === 'acme_not_configured') {
      void loadSettings()
      settingsAnchor.value?.scrollIntoView({ behavior: 'smooth', block: 'start' })
    } else if (e instanceof ApiError && e.code === 'dns_provider_not_configured') {
      void loadDns()
      dnsAnchor.value?.scrollIntoView({ behavior: 'smooth', block: 'start' })
    }
  } finally {
    creating.value = false
  }
}

async function saveProvider(id: string, credentials: Record<string, string>) {
  await saveDns(id, credentials)
  createError.value = ''
}

// 删除确认：失败（如 409：还被入站或面板 HTTPS 引用）的原因留在对话框里。
const deleteTarget = ref<Cert | null>(null)
const confirmDelete = () => remove(deleteTarget.value!.id)

// ---- 上传与替换 ----
const uploadOpen = ref(false)
const uploadTarget = ref<Cert | null>(null)
function openUpload(target: Cert | null) {
  uploadTarget.value = target
  uploadOpen.value = true
}
async function submitUpload(body: CertUpload) {
  const target = uploadTarget.value
  await (target ? replace(target.id, body) : upload(body))
  notify(target ? t('certs.replaced', { domain: target.domain }) : t('certs.uploaded'), true)
}

// ---- 手动续签：结果在轮询到之后提示一次 ----
// 缺省的 8 秒与关闭钮由 App.vue 的 Toaster 统一给。
function notify(text: string, ok: boolean) {
  if (ok) toast.success(text)
  else toast.error(text)
}

/** 发起了续签、还在等结果的证书：id → 发起之前的状态。 */
const renewals = new Map<number, Cert>()
async function startRenew(c: Cert) {
  try {
    await renew(c.id)
  } catch (e) {
    notify(renewErrorText(e), false)
    return
  }
  renewals.set(c.id, c)
  checkRenewals(certs.value)
}
function checkRenewals(list: Cert[]) {
  for (const [id, before] of renewals) {
    const after = list.find((c) => c.id === id)
    const outcome = after && renewOutcome(before, after)
    if (!after || outcome) renewals.delete(id)
    if (outcome) notify(t('certs.snack', { domain: after!.domain, text: outcome.text }), outcome.ok)
  }
}
watch(certs, checkRenewals)

// ---- ACME 设置 ----
const draft = reactive<CertSettings>({ email: '', ca: '', agreed: false, http_port: 0 })
watch(
  saved,
  (s) => {
    if (s) Object.assign(draft, { email: s.email, ca: s.ca, agreed: s.agreed, http_port: s.http_port })
  },
  { immediate: true },
)
const draftCa = computed(() => saved.value?.cas.find((c) => c.id === draft.ca))
const caItems = computed(() => (saved.value?.cas ?? []).map((c) => ({ value: c.id, label: c.name })))
const agreeId = useId()
const dirty = computed(() => !!saved.value && (Object.keys(draft) as (keyof CertSettings)[]).some((k) => draft[k] !== saved.value![k]))

// 条款是各 CA 自己的：换了 CA 就要对新的条款重新勾选，换回原来的则恢复已保存的同意状态。
function onCaChange(id: unknown) {
  draft.ca = id as string
  const s = saved.value
  draft.agreed = !!s && id === s.ca && s.agreed
}

const saving = ref(false)
const saveError = ref('')
const notice = ref('')
async function submitSettings() {
  saving.value = true
  saveError.value = notice.value = ''
  const caChanged = !!saved.value && draft.ca !== saved.value.ca
  try {
    await save({ ...draft, email: draft.email.trim(), http_port: Number(draft.http_port ?? 0) })
    notice.value = caChanged ? t('certs.savedCaChanged') : t('certs.saved')
    createError.value = ''
  } catch (e) {
    saveError.value = errorText(e)
  } finally {
    saving.value = false
  }
}

interface FileLine {
  label: string
  path: string
}
const fileLines = (c: Cert): FileLine[] => [
  { label: t('certs.certFile'), path: c.cert_file },
  { label: t('certs.keyFile'), path: c.key_file },
]
</script>

<template>
  <div class="p-4 md:p-6">
    <PageHeader :title="t('certs.title')" />

    <!-- 每列至少 28rem，窄了自动退成一列；两列各自竖排，高矮不一时矮的下面不留空 -->
    <div class="grid grid-cols-[repeat(auto-fit,minmax(min(100%,28rem),1fr))] items-start gap-4">
      <div class="flex flex-col gap-4">
        <SectionCard :title="t('certs.request')">
          <div class="flex flex-col gap-4">
            <Notice v-if="saved && !ready" tone="info">{{ t('certs.needSettings') }}</Notice>

            <form @submit.prevent="submitCreate">
              <FieldGroup>
                <FormField v-slot="{ id }" :label="t('certs.domain')">
                  <div class="flex gap-3">
                    <Input :id="id" v-model="domain" :placeholder="t('certs.domainPlaceholder')" :disabled="creating" />
                    <Button type="submit" :disabled="creating || !domain.trim()">
                      <Spinner v-if="creating" data-icon="inline-start" />
                      {{ t('certs.submit') }}
                    </Button>
                  </div>
                </FormField>
                <FormField v-slot="{ describedby }" :label="t('certs.challenge')" :description="wildcard ? t('certs.wildcardOnlyDns') : undefined">
                  <RadioGroup
                    :model-value="challenge"
                    :aria-label="t('certs.challenge')"
                    :aria-describedby="describedby"
                    class="flex flex-wrap gap-x-6 gap-y-2"
                    @update:model-value="chosenChallenge = $event as Challenge"
                  >
                    <Field orientation="horizontal" class="w-auto" :data-disabled="httpDisabled ? 'true' : undefined">
                      <RadioGroupItem :id="`${radioId}-http`" value="http-01" :disabled="httpDisabled" />
                      <FieldLabel :for="`${radioId}-http`" class="font-normal">HTTP-01</FieldLabel>
                    </Field>
                    <Field orientation="horizontal" class="w-auto" :data-disabled="creating ? 'true' : undefined">
                      <RadioGroupItem :id="`${radioId}-dns`" value="dns-01" :disabled="creating" />
                      <FieldLabel :for="`${radioId}-dns`" class="font-normal">{{ t('certs.dnsLabel') }}</FieldLabel>
                    </Field>
                  </RadioGroup>
                </FormField>
                <FormField v-if="challenge === 'dns-01' && providerItems.length > 1" v-slot="{ id }" :label="t('certs.provider')">
                  <Select :model-value="provider" :disabled="creating" @update:model-value="chosenProvider = $event as string">
                    <SelectTrigger :id="id" class="w-full"><SelectValue :placeholder="t('certs.provider')" /></SelectTrigger>
                    <SelectContent>
                      <SelectItem v-for="p in providerItems" :key="p.value" :value="p.value">{{ p.label }}</SelectItem>
                    </SelectContent>
                  </Select>
                </FormField>
              </FieldGroup>
            </form>

            <Notice v-if="challenge === 'dns-01' && providers && !providerConfigured" tone="info">{{ t('certs.needProvider') }}</Notice>
            <Notice v-if="createError" tone="error">{{ createError }}</Notice>
            <div class="text-sm text-muted-foreground">
              <p v-if="challenge === 'dns-01'">{{ t('certs.dnsHelp') }}</p>
              <!-- scope="global"：面板只有全局的 i18n，缺省的 parent 作用域找不到父级，开发模式会报警告 -->
              <i18n-t v-else keypath="certs.httpHelp" tag="p" scope="global">
                <template #path><code>/.well-known/acme-challenge/</code></template>
                <template #port><code>{{ saved?.http_port ?? 80 }}</code></template>
              </i18n-t>
            </div>
          </div>
        </SectionCard>

        <SectionCard :title="t('certs.list')">
          <template #extra>
            <Button type="button" variant="outline" @click="openUpload(null)">
              <Upload data-icon="inline-start" />
              {{ t('certs.upload') }}
            </Button>
          </template>

          <Notice v-if="loadError" tone="error">{{ loadError }}</Notice>
          <ul v-else-if="certs.length" class="divide-y">
            <li v-for="c in certs" :key="c.id" class="py-4 first:pt-0 last:pb-0">
              <div class="flex flex-wrap items-center justify-between gap-x-3 gap-y-2">
                <div class="flex min-w-0 flex-1 basis-52 flex-wrap items-center gap-2">
                  <span class="font-medium wrap-anywhere">{{ c.domain }}</span>
                  <StatusTag :tone="statusChip(c.status).color">{{ statusChip(c.status).label }}</StatusTag>
                  <Badge variant="outline">{{ sourceLabel(c.source) }}</Badge>
                  <StatusTag v-if="c.renewing" tone="default">
                    <Spinner />
                    {{ t('certs.renewing') }}
                  </StatusTag>
                </div>
                <div class="ml-auto flex items-center gap-1">
                  <Button v-if="c.source === 'acme'" type="button" variant="ghost" size="sm" :disabled="!canRenew(c)" @click="startRenew(c)">
                    <Spinner v-if="c.renewing" data-icon="inline-start" />
                    <RefreshCw v-else data-icon="inline-start" />
                    {{ c.status === 'failed' ? t('certs.retryNow') : t('certs.renew') }}
                  </Button>
                  <Button v-else type="button" variant="ghost" size="sm" @click="openUpload(c)">
                    <ArrowLeftRight data-icon="inline-start" />
                    {{ t('certs.replace') }}
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    :class="dangerGhostClass"
                    :aria-label="t('certs.deleteName', { domain: c.domain })"
                    :title="t('certs.deleteName', { domain: c.domain })"
                    @click="deleteTarget = c"
                  >
                    <Trash2 />
                  </Button>
                </div>
              </div>

              <div class="mt-2 text-sm text-muted-foreground">
                <div v-if="c.names.length > 1">{{ t('certs.covers', { names: c.names.join(t('common.listSep')) }) }}</div>
                <div v-if="c.source === 'acme'">{{ t('certs.challengeLine', { challenge: challengeText(c, providers ?? []) }) }}</div>
                <div v-else>{{ t('certs.customNote') }}</div>
                <div>{{ t('certs.expiresLabel') }}<span :class="EXPIRY_CLASS[expiryLevel(c.not_after)]">{{ expiryText(c.not_after) }}</span></div>
                <div v-if="c.last_result">{{ lastResultText(c) }}</div>
              </div>

              <Notice v-if="certProblem(c)?.kind === 'failed'" tone="error" class="mt-3">
                {{ t('certs.firstFailed', { error: certProblem(c)!.text }) }}
              </Notice>
              <Notice v-else-if="certProblem(c)?.kind === 'renewal'" tone="warning" class="mt-3">
                {{ t('certs.renewalFailed', { error: certProblem(c)!.text }) }}
              </Notice>

              <div v-if="c.cert_file" class="mt-3 flex flex-col gap-2">
                <!-- 手机宽度：标签与复制按钮一行，路径单独占一行，免得路径被挤成窄窄的一列 -->
                <div v-for="f in fileLines(c)" :key="f.path" class="flex flex-wrap items-center gap-2 md:flex-nowrap">
                  <span class="shrink-0 text-sm text-muted-foreground max-md:flex-1">{{ f.label }}</span>
                  <code class="min-w-0 flex-1 font-mono text-xs wrap-anywhere max-md:order-3 max-md:basis-full">{{ f.path }}</code>
                  <CopyButton :text="f.path" />
                </div>
              </div>
            </li>
          </ul>
          <p v-else class="text-sm text-muted-foreground">{{ t('certs.empty') }}</p>
        </SectionCard>
      </div>

      <div class="flex flex-col gap-4">
        <div ref="settingsAnchor">
          <Notice v-if="settingsLoadError" tone="error">{{ settingsLoadError }}</Notice>
          <div v-else-if="!saved" class="flex flex-col gap-3">
            <Skeleton v-for="i in 4" :key="i" class="h-5 w-full" />
          </div>
          <SectionCard v-else :title="t('certs.acme')">
            <form @submit.prevent="submitSettings">
              <FieldGroup>
                <FormField v-slot="{ id }" :label="t('certs.email')" :description="t('certs.emailHint')">
                  <Input :id="id" v-model="draft.email" type="email" placeholder="admin@example.com" :disabled="saving" />
                </FormField>
                <FormField v-slot="{ id }" :label="t('certs.ca')">
                  <Select :model-value="draft.ca" :disabled="saving" @update:model-value="onCaChange">
                    <SelectTrigger :id="id" class="w-full"><SelectValue :placeholder="t('certs.ca')" /></SelectTrigger>
                    <SelectContent>
                      <SelectItem v-for="c in caItems" :key="c.value" :value="c.value">{{ c.label }}</SelectItem>
                    </SelectContent>
                  </Select>
                </FormField>
                <Field orientation="horizontal">
                  <Checkbox :id="agreeId" v-model="draft.agreed" :disabled="saving" />
                  <FieldLabel :for="agreeId" class="font-normal">
                    <i18n-t keypath="certs.agree" tag="span" scope="global">
                      <template #ca>{{ draftCa?.name }}</template>
                      <template #terms>
                        <a :href="draftCa?.terms_url" target="_blank" rel="noopener noreferrer" class="inline-flex items-center gap-1 text-primary underline-offset-4 hover:underline">
                          {{ t('certs.terms') }}<ExternalLink class="size-3.5" />
                        </a>
                      </template>
                    </i18n-t>
                  </FieldLabel>
                </Field>

                <Collapsible>
                  <!-- -ml-2.5 抵掉按钮自己的左内边距，「高级」二字与上面的表单项左对齐 -->
                  <CollapsibleTrigger as-child>
                    <Button type="button" variant="ghost" size="sm" class="-ml-2.5">
                      {{ t('common.advanced') }}
                      <ChevronDown data-icon="inline-end" class="transition-transform group-aria-expanded/button:rotate-180" />
                    </Button>
                  </CollapsibleTrigger>
                  <CollapsibleContent class="pt-4">
                    <FormField v-slot="{ id, describedby }" :label="t('certs.httpPort')" :description="t('certs.httpPortHint')">
                      <NumberInput :id="id" v-model="draft.http_port" :min="1" :max="65535" :disabled="saving" :aria-describedby="describedby" />
                    </FormField>
                  </CollapsibleContent>
                </Collapsible>

                <Notice v-if="saveError" tone="error">{{ saveError }}</Notice>
                <Notice v-if="notice && !dirty" tone="success" closable @close="notice = ''">{{ notice }}</Notice>

                <div class="flex justify-end">
                  <Button type="submit" :disabled="!dirty || saving">
                    <Spinner v-if="saving" data-icon="inline-start" />
                    {{ t('common.save') }}
                  </Button>
                </div>
              </FieldGroup>
            </form>
          </SectionCard>
        </div>

        <div ref="dnsAnchor" class="flex flex-col gap-4">
          <Notice v-if="dnsLoadError" tone="error">{{ dnsLoadError }}</Notice>
          <div v-else-if="!providers" class="flex flex-col gap-3">
            <Skeleton v-for="i in 4" :key="i" class="h-5 w-full" />
          </div>
          <template v-else>
            <DnsProviderCard v-for="p in providers" :key="p.id" :provider="p" :save="saveProvider" :clear="clearDns" />
          </template>
        </div>
      </div>
    </div>
  </div>

  <CertUploadDialog v-model="uploadOpen" :target="uploadTarget" :submit="submitUpload" />

  <ConfirmDeleteDialog :open="deleteTarget !== null" :title="t('certs.deleteTitle')" :confirm="confirmDelete" :describe="deleteCertErrorText" @close="deleteTarget = null">
    {{ t('certs.deleteText', { domain: deleteTarget?.domain ?? '' }) }}
  </ConfirmDeleteDialog>
</template>
