import { ref } from 'vue'
import { listCerts, type Cert } from '../api/certs'
import * as api from '../api/inbounds'
import { errorText } from '../api/errors'
import { getSettings } from '../api/settings'
import { nodeHost as nodeHostOf } from '../utils/inbounds'

/** 入站列表与操作。列表只属于入站页，每次调用得到独立的实例。 */
export function useInbounds() {
  const inbounds = ref<api.Inbound[]>([])
  const protocols = ref<api.ProtocolInfo[]>([])
  /** 面板证书：表单里选证书、列表里显示绑定的证书域名。 */
  const certs = ref<Cert[]>([])
  /** 节点地址，只用于提示证书域名对不对得上；读不到为空串。 */
  const nodeHost = ref('')
  const loaded = ref(false)
  const loadError = ref('')

  async function load() {
    loadError.value = ''
    // 节点地址只用于表单里的提示，读不到不影响入站页。
    getSettings()
      .then((s) => (nodeHost.value = nodeHostOf(s)))
      .catch(() => {})
    try {
      ;[inbounds.value, protocols.value, certs.value] = await Promise.all([api.listInbounds(), api.listProtocols(), listCerts()])
      loaded.value = true
    } catch (e) {
      loadError.value = errorText(e)
    }
  }

  // 改动都以服务端返回的为准（它补全了默认值、推出了公钥），不在本地猜。
  function replace(updated: api.Inbound) {
    inbounds.value = inbounds.value.map((i) => (i.id === updated.id ? updated : i))
  }

  async function create(input: api.InboundInput) {
    const created = await api.createInbound(input)
    inbounds.value = [...inbounds.value, created]
    return created
  }

  async function update(id: number, input: api.InboundInput) {
    const updated = await api.updateInbound(id, input)
    replace(updated)
    return updated
  }

  async function setEnabled(id: number, enabled: boolean) {
    replace(await api.setInboundEnabled(id, enabled))
  }

  async function remove(id: number) {
    await api.deleteInbound(id)
    inbounds.value = inbounds.value.filter((i) => i.id !== id)
  }

  return { inbounds, protocols, certs, nodeHost, loaded, loadError, load, create, update, setEnabled, remove }
}
