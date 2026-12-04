import * as api from '../api/coreTemplate'
import { useSavedText } from './useSavedText'

/** 设置里「核心模板」的已保存值。 */
export const useCoreTemplate = () =>
  useSavedText(
    async () => (await api.getCoreTemplate()).template,
    async (text) => (await api.setCoreTemplate(text)).template,
  )
