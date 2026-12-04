import { ref } from 'vue'
import * as api from '../api/certs'
import { errorText } from '../api/errors'
import { needsPolling } from '../utils/certs'
import { usePolling } from './usePolling'

/** 签发在后台进行，通常几十秒；3 秒一次足够及时又不压后端。 */
const POLL_MS = 3000

/** 证书列表。挂载后取一次；只要有证书在等待签发或续签就持续轮询，全部稳定后自动停（usePolling 的 paused）。 */
export function useCerts() {
  const certs = ref<api.Cert[]>([])
  const loadError = ref('')

  const refresh = usePolling(
    async () => {
      try {
        certs.value = await api.listCerts()
        loadError.value = ''
      } catch (e) {
        loadError.value = errorText(e)
      }
    },
    POLL_MS,
    () => !needsPolling(certs.value),
  )

  // 改动失败把错误抛给调用方显示；成功后重新读取（新登记的证书是 pending，随即进入轮询）。
  const then = (p: Promise<unknown>) => p.then(refresh)

  return {
    certs,
    loadError,
    create: (c: api.NewCert) => then(api.createCert(c)),
    upload: (body: api.CertUpload) => then(api.uploadCert(body)),
    replace: (id: number, body: api.CertUpload) => then(api.replaceCert(id, body)),
    renew: (id: number) => then(api.renewCert(id)),
    remove: (id: number) => then(api.deleteCert(id)),
  }
}
