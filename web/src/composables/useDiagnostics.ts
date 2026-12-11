import { ref } from 'vue'
import * as api from '../api/diagnostics'
import { errorText } from '../api/errors'

// 模块级：面板的开合与结果跨页面保留（点"前往"之后照着改），刷新即清空。
const open = ref(false)
const report = ref<api.DiagReport | null>(null)
const running = ref(false)
const error = ref('')

async function run() {
  if (running.value) return
  running.value = true
  error.value = ''
  try {
    report.value = await api.runDiagnostics()
  } catch (e) {
    error.value = errorText(e)
  } finally {
    running.value = false
  }
}

export const useDiagnostics = () => ({ open, report, running, error, run })
