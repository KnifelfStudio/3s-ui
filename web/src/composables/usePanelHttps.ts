import { ref } from 'vue'
import { errorText } from '../api/errors'
import * as api from '../api/panelHttps'

// 「面板 HTTPS」卡片与各处的「重启面板」按钮共用一份：按钮据它算出重启后要去的地址。
const saved = ref<api.PanelHttps | null>(null)
const loadError = ref('')

async function load() {
  loadError.value = ''
  try {
    saved.value = await api.getPanelHttps()
  } catch (e) {
    loadError.value = errorText(e)
  }
}

async function save(certId: number, port: number) {
  saved.value = await api.updatePanelHttps(certId, port)
}

/** 设置页「面板 HTTPS」区的状态：保存的设置与这次启动时的监听状态，以及保存（重启面板后生效）。 */
export const usePanelHttps = () => ({ saved, loadError, load, save })
