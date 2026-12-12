<script setup lang="ts">
import { RefreshCw } from '@lucide/vue'
import { computed, ref, useId, watch } from 'vue'
import { Button } from '@/components/ui/button'
import { FieldGroup } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Spinner } from '@/components/ui/spinner'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import type { Cert } from '../api/certs'
import { errorText } from '../api/errors'
import type { Inbound, InboundInput, ProtocolInfo, TlsMode, TransportType } from '../api/inbounds'
import { t } from '../i18n'
import { bindableCerts, certCovers, certMatchHint, expiryText, isWildcard, statusChip } from '../utils/certs'
import {
  CERT_SOURCES,
  certReady,
  certSourceLabel,
  CONGESTION_CONTROLS,
  emptyDraft,
  fromInbound,
  hasProtocolOptions,
  inboundHost,
  PROTOCOL_LABELS,
  SNELL_OBFS,
  SNELL_SHAPINGS,
  SNELL_VERSIONS,
  snellObfsLabel,
  snellShapingLabel,
  snellVersionLabel,
  tlsLabel,
  toInput,
  TRANSPORT_LABELS,
  realityBlocks,
  usesPathHost,
  type CertSource,
  type Draft,
  type SnellObfs,
  type SnellShaping,
  type SnellVersion,
} from '../utils/inbounds'
import CopyButton from './CopyButton.vue'
import FormDialog from './FormDialog.vue'
import FormField from './FormField.vue'
import HysteriaMasqueradeFields from './HysteriaMasqueradeFields.vue'
import InboundTlsTuning from './InboundTlsTuning.vue'
import Notice from './Notice.vue'
import NumberInput from './NumberInput.vue'
import OptionalSelect from './OptionalSelect.vue'
import PasswordInput from './PasswordInput.vue'
import SwitchField from './SwitchField.vue'

const props = defineProps<{
  modelValue: boolean
  /** 要编辑的入站；null 表示新建。 */
  target: Inbound | null
  /** 打开时停在哪一页（跳转链接指定）；这个协议没有那一页就停在基础页。 */
  initialTab?: string
  protocols: ProtocolInfo[]
  /** 面板证书（全部状态），表单只列出已签发的。 */
  certs: Cert[]
  /** 节点地址，用来提示证书域名对不对得上；不知道为空串。 */
  nodeHost: string
  /** 保存。抛出的错误显示在对话框里，成功则关闭。 */
  submit: (input: InboundInput, id: number | null) => Promise<void>
}>()
const emit = defineEmits<{ 'update:modelValue': [open: boolean] }>()

// 页签按 3x-ui 的入站表单分：基础 / 协议参数 / 传输 / 安全，外加所有协议都有的「高级」（监听地址与 socket 选项）。
// 协议参数、传输、安全只在这个协议用得上时才有，基础页填完名称就能保存（其余都有默认值，证书会预选第一张已签发的）。
// 表单状态都在这里的 draft 里，不在页签里：reka 的页签内容切走即卸载，没看过的页签照样带着默认值提交。
type Tab = 'basic' | 'protocol' | 'transport' | 'security' | 'advanced'

const editing = computed(() => props.target !== null)
const draft = ref<Draft>(
  emptyDraft(
    props.protocols[0] ?? {
      protocol: 'vless',
      tls_modes: ['reality'],
      transports: [],
      user_routing: true,
      network: 'tcp',
      tls_tuning: { sni: true, alpn: true, versions: true },
    },
  ),
)
const tab = ref<Tab>('basic')
const busy = ref(false)
const error = ref('')
const formId = useId()

// 对话框打开时 reka 把焦点给内容里第一个可聚焦的元素，那是页签的「基础」：名称输入框挂载时先一步聚焦它，
// reka 见焦点已经在内容里就不再抢。函数 ref 在名称框每次重新渲染时也会再被调用，不只是挂载那一次：
// 输入名称时焦点本来就在它上面（聚焦是空操作），提交失败后焦点回到名称框也正合适，所以不再为此另加机制。
function focusName(input: unknown) {
  ;(input as { $el?: HTMLElement } | null)?.$el?.focus()
}

// 每次打开都从头来过：编辑的从入站读出，新建的取第一种协议的默认值。
watch(
  () => props.modelValue,
  (open) => {
    if (!open) return
    draft.value = props.target ? fromInbound(props.target) : emptyDraft(props.protocols[0])
    // 先换好 draft，tabAvailable 才是这个入站的。
    tab.value = props.initialTab && tabAvailable.value[props.initialTab as Tab] ? (props.initialTab as Tab) : 'basic'
    error.value = ''
  },
)

const info = computed(() => props.protocols.find((p) => p.protocol === draft.value.protocol))
const protocolItems = computed(() => props.protocols.map((p) => ({ label: PROTOCOL_LABELS[p.protocol], value: p.protocol })))
const tlsItems = computed(() => (info.value?.tls_modes ?? []).map((m) => ({ label: tlsLabel(m), value: m })))
const transportItems = computed(() =>
  (info.value?.transports ?? [])
    .filter((tr) => !(draft.value.tlsMode === 'reality' && realityBlocks(tr)))
    .map((tr) => ({ label: TRANSPORT_LABELS[tr], value: tr })),
)

const needsCert = computed(() => draft.value.tlsMode === 'tls')
const hasProtocolTab = computed(() => hasProtocolOptions(draft.value.protocol))
const hasTransportTab = computed(() => transportItems.value.length > 0)
// 没有可选的安全方式、也用不上证书与 Reality 的协议（Snell）没有这一页。
const hasSecurityTab = computed(() => tlsItems.value.length > 1 || needsCert.value || draft.value.tlsMode === 'reality')
const tabAvailable = computed<Record<Tab, boolean>>(() => ({
  basic: true,
  protocol: hasProtocolTab.value,
  transport: hasTransportTab.value,
  security: hasSecurityTab.value,
  advanced: true,
}))
// 换协议后当前页可能不存在了：回到基础页。
watch(tabAvailable, (avail) => {
  if (!avail[tab.value]) tab.value = 'basic'
})

// 换协议：TLS 与传输回到新协议的默认；名称和端口是用户已经填的，保留。
function onProtocolChange(protocol: Draft['protocol']) {
  const next = props.protocols.find((p) => p.protocol === protocol)
  if (!next) return
  draft.value.protocol = protocol
  draft.value.tlsMode = next.tls_modes[0]
  draft.value.transport = next.transports[0] ?? ''
}
watch(
  () => draft.value.tlsMode,
  (mode) => {
    if (mode === 'reality' && realityBlocks(draft.value.transport)) draft.value.transport = 'tcp' as TransportType
  },
)

// 单选的按钮组再点一次已选中的会得到空值，忽略它（这两项总得选一个）。
function pickTls(v: unknown) {
  if (typeof v === 'string' && v) draft.value.tlsMode = v as TlsMode
}
function pickCertSource(v: unknown) {
  if (typeof v === 'string' && v) draft.value.certSource = v as CertSource
}

const canSave = computed(() => {
  const d = draft.value
  if (!d.name.trim()) return false
  if (needsCert.value && !certReady(d)) return false
  return !editing.value || d.port !== null // 新建可以留空自动分配，编辑必须有端口
})

const certSourceItems = computed(() => CERT_SOURCES.map((v) => ({ label: certSourceLabel(v), value: v })))
const certOptions = computed(() => bindableCerts(props.certs, draft.value.certId))
const certItems = computed(() =>
  certOptions.value.map((c) => ({
    label: c.domain,
    value: c.id,
    subtitle: c.status === 'issued' ? t('inbounds.certExpires', { time: expiryText(c.not_after) }) : statusChip(c.status).label,
  })),
)
// 选证书时把 SNI 填成证书域名：SNI 空着或还是上一张证书的域名（之前自动填的）才改，用户自己写的不动。
// 泛域名不能当 SNI：当前 SNI 已被它覆盖的保留（如从 a.example.com 换成 *.example.com），否则清掉回到默认的节点地址。
function pickCert(id: number) {
  const domainOf = (cid: number | null) => props.certs.find((c) => c.id === cid)?.domain ?? ''
  const prev = domainOf(draft.value.certId)
  draft.value.certId = id
  if (draft.value.tlsServerName && draft.value.tlsServerName !== prev) return
  const next = domainOf(id)
  if (isWildcard(next)) {
    if (!certCovers(next, draft.value.tlsServerName)) draft.value.tlsServerName = ''
    return
  }
  draft.value.tlsServerName = next
}
// 默认用面板证书：用得上证书而还没选时，预选第一张已签发的（换协议、换成面板证书来源时同样），直接保存就能用。
watch(
  () => [needsCert.value, draft.value.certSource, draft.value.certId, certOptions.value.length],
  () => {
    if (needsCert.value && draft.value.certSource === 'panel' && draft.value.certId === null && certOptions.value.length) {
      pickCert(certOptions.value[0].id)
    }
  },
  { immediate: true },
)
const selectedCert = computed(() => props.certs.find((c) => c.id === draft.value.certId))
const certHint = computed(() => (selectedCert.value ? certMatchHint(selectedCert.value, inboundHost({ node_address: draft.value.nodeAddress }, props.nodeHost)) : ''))

const snellVersionItems = computed(() => SNELL_VERSIONS.map((v) => ({ label: snellVersionLabel(v), value: v })))
const snellObfsItems = computed(() => SNELL_OBFS.map((m) => ({ label: snellObfsLabel(m), value: m })))
const snellShapingItems = computed(() => SNELL_SHAPINGS.map((s) => ({ label: snellShapingLabel(s), value: s })))
// 拥塞控制的取值就是它们自己的名字，不用译。
const congestionItems = CONGESTION_CONTROLS.map((c) => ({ label: c, value: c }))

async function save() {
  if (!info.value) return
  busy.value = true
  error.value = ''
  try {
    await props.submit(toInput(draft.value, info.value), props.target?.id ?? null)
    emit('update:modelValue', false)
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}

const regenerating = computed(() => editing.value && draft.value.tlsMode === 'reality' && draft.value.privateKey === '')
const regeneratingPsk = computed(() => editing.value && draft.value.protocol === 'snell' && draft.value.psk === '')
</script>

<template>
  <FormDialog :model-value="modelValue" :title="editing ? t('inbounds.edit') : t('inbounds.create')" :busy="busy" @update:model-value="emit('update:modelValue', $event)">
    <form :id="formId" class="flex flex-col gap-4" @submit.prevent="save">
      <Notice v-if="error" tone="error">{{ error }}</Notice>

      <Tabs v-model="tab">
        <!-- 协议参数与传输不会同时出现（有协议参数的协议都没有传输层），最多四个页签，360px 宽也排得下 -->
        <TabsList class="w-full">
          <TabsTrigger value="basic">{{ t('common.basic') }}</TabsTrigger>
          <TabsTrigger v-if="hasProtocolTab" value="protocol">{{ t('inbounds.tabProtocol') }}</TabsTrigger>
          <TabsTrigger v-if="hasTransportTab" value="transport">{{ t('inbounds.tabTransport') }}</TabsTrigger>
          <TabsTrigger v-if="hasSecurityTab" value="security">{{ t('inbounds.tabSecurity') }}</TabsTrigger>
          <TabsTrigger value="advanced">{{ t('common.advanced') }}</TabsTrigger>
        </TabsList>

        <TabsContent value="basic" class="pt-2">
          <FieldGroup>
            <FormField v-slot="{ id }" :label="t('inbounds.protocol')">
              <Select :model-value="draft.protocol" :disabled="editing || busy" @update:model-value="onProtocolChange($event as Draft['protocol'])">
                <SelectTrigger :id="id" class="w-full"><SelectValue /></SelectTrigger>
                <SelectContent>
                  <SelectItem v-for="p in protocolItems" :key="p.value" :value="p.value">{{ p.label }}</SelectItem>
                </SelectContent>
              </Select>
            </FormField>
            <FormField v-slot="{ id, describedby }" :label="t('inbounds.name')" :description="t('inbounds.nameHint')">
              <Input :id="id" :ref="focusName" v-model="draft.name" maxlength="64" autocomplete="off" :disabled="busy" :aria-describedby="describedby" />
            </FormField>
            <FormField v-slot="{ id, describedby }" :label="t('inbounds.portLabel')" :description="editing ? t('inbounds.portHintEdit') : t('inbounds.portHintCreate')">
              <NumberInput :id="id" v-model="draft.port" :min="1" :max="65535" :placeholder="editing ? '' : t('inbounds.portAuto')" :disabled="busy" :aria-describedby="describedby" />
            </FormField>
            <FormField v-slot="{ id, describedby }" :label="t('inbounds.nodeAddress')" :description="t('inbounds.nodeAddressHint')">
              <Input :id="id" v-model="draft.nodeAddress" :placeholder="nodeHost ? t('inbounds.nodeAddressFollow', { host: nodeHost }) : ''" autocomplete="off" :disabled="busy" :aria-describedby="describedby" />
            </FormField>
            <FormField v-slot="{ id, describedby }" :label="t('inbounds.listenAddress')" :description="t('inbounds.listenAddressHint')">
              <Input :id="id" v-model="draft.listenAddress" placeholder="::" autocomplete="off" :disabled="busy" :aria-describedby="describedby" />
            </FormField>
            <!-- 证书在「安全」页选；这里只在还没配好时提醒去哪里配 -->
            <Notice v-if="needsCert && !certReady(draft)" tone="info">{{ t('inbounds.certNeeded') }}</Notice>
          </FieldGroup>
        </TabsContent>

        <TabsContent v-if="hasProtocolTab" value="protocol" class="pt-2">
          <FieldGroup>
            <template v-if="draft.protocol === 'hysteria2'">
              <FormField v-slot="{ id, describedby }" :label="t('inbounds.obfsPassword')" :description="t('inbounds.obfsHint')">
                <PasswordInput :id="id" v-model="draft.obfsPassword" autocomplete="new-password" :disabled="busy" :aria-describedby="describedby" />
              </FormField>
              <FormField v-slot="{ id, describedby }" :label="t('inbounds.upMbps')" :description="t('inbounds.bandwidthHint')">
                <NumberInput :id="id" v-model="draft.upMbps" :min="1" :max="1000000" :placeholder="t('inbounds.unlimited')" :disabled="busy || draft.ignoreClientBandwidth" :aria-describedby="describedby" />
              </FormField>
              <FormField v-slot="{ id }" :label="t('inbounds.downMbps')">
                <NumberInput :id="id" v-model="draft.downMbps" :min="1" :max="1000000" :placeholder="t('inbounds.unlimited')" :disabled="busy || draft.ignoreClientBandwidth" />
              </FormField>
              <SwitchField
                v-model="draft.ignoreClientBandwidth"
                :label="t('inbounds.ignoreClientBandwidth')"
                :description="t('inbounds.ignoreClientBandwidthHint')"
                :disabled="busy || !!draft.upMbps || !!draft.downMbps"
              />
              <FormField v-slot="{ id, describedby }" :label="t('inbounds.portRange')" :description="t('inbounds.portRangeHint')">
                <Input :id="id" v-model="draft.portRange" placeholder="20000-30000,40000-40100" autocomplete="off" :disabled="busy" :aria-describedby="describedby" />
              </FormField>
              <HysteriaMasqueradeFields v-model="draft" :busy="busy" />
            </template>

            <template v-else-if="draft.protocol === 'trojan'">
              <FormField v-if="draft.transport === 'tcp'" v-slot="{ id, describedby }" :label="t('inbounds.fallbackServer')" :description="t('inbounds.fallbackHint')">
                <Input :id="id" v-model="draft.fallbackServer" placeholder="127.0.0.1" autocomplete="off" :disabled="busy" :aria-describedby="describedby" />
              </FormField>
              <FormField v-if="draft.transport === 'tcp'" v-slot="{ id }" :label="t('inbounds.fallbackPort')">
                <NumberInput :id="id" v-model="draft.fallbackPort" :min="1" :max="65535" placeholder="8080" :disabled="busy" />
              </FormField>
              <Notice v-else tone="info">{{ t('inbounds.fallbackTcpOnly') }}</Notice>
            </template>

            <FormField v-else-if="draft.protocol === 'anytls'" v-slot="{ id, describedby }" :label="t('inbounds.paddingScheme')" :description="t('inbounds.paddingSchemeHint')">
              <Textarea :id="id" v-model="draft.paddingScheme" class="max-h-56 min-h-28 font-mono" :placeholder="t('inbounds.paddingSchemeDefault')" spellcheck="false" autocomplete="off" :disabled="busy" :aria-describedby="describedby" />
            </FormField>

            <template v-else-if="draft.protocol === 'tuic'">
              <FormField v-slot="{ id }" :label="t('inbounds.congestion')">
                <OptionalSelect :id="id" v-model="draft.congestionControl" :items="congestionItems" :empty-label="t('inbounds.versionDefault', { v: 'bbr' })" :disabled="busy" />
              </FormField>
              <SwitchField v-model="draft.zeroRtt" :label="t('inbounds.zeroRtt')" :disabled="busy" />
              <FormField v-slot="{ id, describedby }" :label="t('inbounds.authTimeout')" :description="t('inbounds.authTimeoutHint')">
                <NumberInput :id="id" v-model="draft.authTimeout" :min="1" :max="60" placeholder="3" :disabled="busy" :aria-describedby="describedby">
                  <template #suffix>{{ t('inbounds.seconds') }}</template>
                </NumberInput>
              </FormField>
            </template>

            <template v-else-if="draft.protocol === 'snell'">
              <Notice tone="info">{{ t('inbounds.snellNote') }}</Notice>
              <FormField v-slot="{ id, describedby }" :label="t('inbounds.snellVersion')" :description="t('inbounds.snellVersionHint')">
                <Select :model-value="draft.snellVersion" :disabled="busy" @update:model-value="draft.snellVersion = $event as SnellVersion">
                  <SelectTrigger :id="id" class="w-full" :aria-describedby="describedby"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem v-for="v in snellVersionItems" :key="v.value" :value="v.value">{{ v.label }}</SelectItem>
                  </SelectContent>
                </Select>
              </FormField>
              <FormField v-slot="{ id, describedby }" :label="t('inbounds.psk')" :description="t('inbounds.pskHint')">
                <div class="flex items-center gap-2">
                  <PasswordInput
                    :id="id"
                    v-model="draft.psk"
                    :placeholder="editing ? t('inbounds.pskRegen') : t('inbounds.pskAuto')"
                    autocomplete="new-password"
                    :disabled="busy"
                    :aria-describedby="describedby"
                  />
                  <Button v-if="editing" type="button" variant="outline" size="icon" :disabled="busy" :aria-label="t('inbounds.pskRegen')" :title="t('inbounds.pskRegen')" @click="draft.psk = ''">
                    <RefreshCw />
                  </Button>
                </div>
              </FormField>
              <Notice v-if="regeneratingPsk" tone="warning">{{ t('inbounds.regenerating') }}</Notice>
              <FormField v-if="draft.snellVersion === 5" v-slot="{ id, describedby }" :label="t('inbounds.snellObfs')" :description="t('inbounds.snellObfsHint')">
                <Select :model-value="draft.snellObfs" :disabled="busy" @update:model-value="draft.snellObfs = $event as SnellObfs">
                  <SelectTrigger :id="id" class="w-full" :aria-describedby="describedby"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem v-for="o in snellObfsItems" :key="o.value" :value="o.value">{{ o.label }}</SelectItem>
                  </SelectContent>
                </Select>
              </FormField>
              <FormField v-else v-slot="{ id, describedby }" :label="t('inbounds.snellShaping')" :description="t('inbounds.snellShapingHint')">
                <Select :model-value="draft.snellShaping" :disabled="busy" @update:model-value="draft.snellShaping = $event as SnellShaping">
                  <SelectTrigger :id="id" class="w-full" :aria-describedby="describedby"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem v-for="s in snellShapingItems" :key="s.value" :value="s.value">{{ s.label }}</SelectItem>
                  </SelectContent>
                </Select>
              </FormField>
            </template>
          </FieldGroup>
        </TabsContent>

        <TabsContent v-if="hasTransportTab" value="transport" class="pt-2">
          <FieldGroup>
            <FormField v-slot="{ id }" :label="t('inbounds.transport')">
              <Select :model-value="draft.transport" :disabled="busy" @update:model-value="draft.transport = $event as TransportType">
                <SelectTrigger :id="id" class="w-full"><SelectValue /></SelectTrigger>
                <SelectContent>
                  <SelectItem v-for="tr in transportItems" :key="tr.value" :value="tr.value">{{ tr.label }}</SelectItem>
                </SelectContent>
              </Select>
            </FormField>
            <template v-if="usesPathHost(draft.transport)">
              <FormField v-slot="{ id, describedby }" :label="t('inbounds.wsPath')" :description="t('inbounds.wsPathHint')">
                <Input :id="id" v-model="draft.wsPath" :placeholder="editing ? '' : t('inbounds.autoGenerate')" autocomplete="off" :disabled="busy" :aria-describedby="describedby" />
              </FormField>
              <FormField v-slot="{ id }" :label="t('inbounds.wsHost')">
                <Input :id="id" v-model="draft.wsHost" autocomplete="off" :disabled="busy" />
              </FormField>
            </template>
            <FormField v-else-if="draft.transport === 'grpc'" v-slot="{ id }" :label="t('inbounds.grpcService')">
              <Input :id="id" v-model="draft.grpcService" :placeholder="editing ? '' : t('inbounds.autoGenerate')" autocomplete="off" :disabled="busy" />
            </FormField>
          </FieldGroup>
        </TabsContent>

        <TabsContent v-if="hasSecurityTab" value="security" class="pt-2">
          <FieldGroup>
            <FormField v-if="tlsItems.length > 1" v-slot="{ describedby }" :label="t('inbounds.security')">
              <ToggleGroup type="single" variant="outline" size="sm" :spacing="1" :model-value="draft.tlsMode" :disabled="busy" :aria-label="t('inbounds.security')" :aria-describedby="describedby" @update:model-value="pickTls">
                <ToggleGroupItem v-for="m in tlsItems" :key="m.value" :value="m.value">{{ m.label }}</ToggleGroupItem>
              </ToggleGroup>
            </FormField>

            <template v-if="needsCert">
              <FormField v-slot="{ describedby }" :label="t('inbounds.certSource')" :description="t('inbounds.certSourceHint')">
                <ToggleGroup
                  type="single"
                  variant="outline"
                  size="sm"
                  :spacing="1"
                  :model-value="draft.certSource"
                  :disabled="busy"
                  :aria-label="t('inbounds.certSource')"
                  :aria-describedby="describedby"
                  @update:model-value="pickCertSource"
                >
                  <ToggleGroupItem v-for="s in certSourceItems" :key="s.value" :value="s.value">{{ s.label }}</ToggleGroupItem>
                </ToggleGroup>
              </FormField>
              <template v-if="draft.certSource === 'panel'">
                <!-- 下拉里是证书页里已签发的面板证书，选一张即可；续签后自动生效。没有证书时下拉是禁用的，显示占位 -->
                <FormField v-slot="{ id, describedby }" :label="t('inbounds.cert')" :description="t('inbounds.certHint')">
                  <Select :model-value="draft.certId ?? undefined" :disabled="busy || !certItems.length" @update:model-value="pickCert($event as number)">
                    <SelectTrigger :id="id" class="w-full" :aria-describedby="describedby"><SelectValue :placeholder="t('inbounds.certPlaceholder')" /></SelectTrigger>
                    <SelectContent>
                      <SelectItem v-for="c in certItems" :key="c.value" :value="c.value">
                        {{ c.label }}
                        <span class="text-muted-foreground">{{ c.subtitle }}</span>
                      </SelectItem>
                    </SelectContent>
                  </Select>
                </FormField>
                <Notice v-if="!certItems.length" tone="info">
                  <!-- scope="global"：面板只有全局的 i18n，缺省的 parent 作用域找不到父级，开发模式会报警告 -->
                  <i18n-t keypath="inbounds.noCerts" tag="span" scope="global">
                    <template #link>
                      <router-link :to="{ name: 'certs' }" class="underline underline-offset-4" @click="emit('update:modelValue', false)">{{ t('inbounds.certsPage') }}</router-link>
                    </template>
                  </i18n-t>
                </Notice>
                <Notice v-else-if="selectedCert && selectedCert.status !== 'issued'" tone="warning">
                  {{ t('inbounds.certUnavailable', { status: statusChip(selectedCert.status).label }) }}
                </Notice>
                <Notice v-else-if="certHint" tone="warning">{{ certHint }}</Notice>
              </template>
              <template v-else>
                <FormField v-slot="{ id, describedby }" :label="t('inbounds.certFile')" :description="t('inbounds.certFileHint')">
                  <Input :id="id" v-model="draft.certificatePath" placeholder="/path/to/fullchain.pem" autocomplete="off" :disabled="busy" :aria-describedby="describedby" />
                </FormField>
                <FormField v-slot="{ id }" :label="t('inbounds.keyFile')">
                  <Input :id="id" v-model="draft.keyPath" placeholder="/path/to/privkey.pem" autocomplete="off" :disabled="busy" />
                </FormField>
                <Notice v-if="!certReady(draft)" tone="info">{{ t('inbounds.certManualMissing') }}</Notice>
              </template>
              <InboundTlsTuning v-if="info" v-model="draft" :tuning="info.tls_tuning" :busy="busy" />
            </template>

            <template v-if="draft.tlsMode === 'reality'">
              <FormField v-slot="{ id, describedby }" :label="t('inbounds.handshakeServer')" :description="t('inbounds.handshakeServerHint')">
                <Input :id="id" v-model="draft.handshakeServer" placeholder="www.microsoft.com" autocomplete="off" :disabled="busy" :aria-describedby="describedby" />
              </FormField>
              <FormField v-slot="{ id }" :label="t('inbounds.handshakePort')">
                <NumberInput :id="id" v-model="draft.handshakePort" :min="1" :max="65535" placeholder="443" :disabled="busy" />
              </FormField>
              <FormField v-slot="{ id, describedby }" label="Short ID" :description="t('inbounds.shortIdHint')">
                <Input :id="id" v-model="draft.shortId" :placeholder="editing ? '' : t('inbounds.autoGenerate')" autocomplete="off" :disabled="busy" :aria-describedby="describedby" />
              </FormField>
              <FormField v-slot="{ id, describedby }" :label="t('inbounds.privateKey')" :description="t('inbounds.privateKeyHint')">
                <div class="flex items-center gap-2">
                  <PasswordInput
                    :id="id"
                    v-model="draft.privateKey"
                    :placeholder="editing ? t('inbounds.privateKeyRegen') : t('inbounds.privateKeyAuto')"
                    autocomplete="new-password"
                    :disabled="busy"
                    :aria-describedby="describedby"
                  />
                  <Button v-if="editing" type="button" variant="outline" size="icon" :disabled="busy" :aria-label="t('inbounds.privateKeyRegen')" :title="t('inbounds.privateKeyRegen')" @click="draft.privateKey = ''">
                    <RefreshCw />
                  </Button>
                </div>
              </FormField>
              <Notice v-if="regenerating" tone="warning">{{ t('inbounds.regenerating') }}</Notice>
              <div v-if="editing && draft.publicKey" class="flex flex-col items-start gap-1">
                <div class="text-sm text-muted-foreground">{{ t('inbounds.publicKey') }}</div>
                <code class="rounded-md bg-muted px-2 py-1 font-mono text-xs break-all">{{ draft.publicKey }}</code>
                <CopyButton :text="draft.publicKey" />
              </div>
            </template>
          </FieldGroup>
        </TabsContent>

        <TabsContent value="advanced" class="pt-2">
          <FieldGroup>
            <!-- TCP Fast Open 与 MPTCP 只对 TCP 监听有意义，基于 QUIC 的协议（UDP）没有 -->
            <template v-if="info?.network === 'tcp'">
              <SwitchField v-model="draft.tcpFastOpen" :label="t('inbounds.tcpFastOpen')" :description="t('inbounds.tcpFastOpenHint')" :disabled="busy" />
              <SwitchField v-model="draft.mptcp" :label="t('inbounds.mptcp')" :description="t('inbounds.mptcpHint')" :disabled="busy" />
            </template>
            <Notice v-else tone="info">{{ t('inbounds.noSockopt') }}</Notice>
            <template v-if="info?.multiplex">
              <SwitchField v-model="draft.multiplex" :label="t('inbounds.multiplex')" :description="t('inbounds.multiplexHint')" :disabled="busy" />
              <SwitchField v-if="draft.multiplex" v-model="draft.multiplexPadding" :label="t('inbounds.multiplexPadding')" :description="t('inbounds.multiplexPaddingHint')" :disabled="busy" />
            </template>
          </FieldGroup>
        </TabsContent>
      </Tabs>
    </form>

    <template #footer>
      <Button type="button" variant="outline" :disabled="busy" @click="emit('update:modelValue', false)">{{ t('common.cancel') }}</Button>
      <Button type="submit" :form="formId" :disabled="!canSave || busy">
        <Spinner v-if="busy" data-icon="inline-start" />
        {{ editing ? t('common.save') : t('common.create') }}
      </Button>
    </template>
  </FormDialog>
</template>
