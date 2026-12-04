<script setup lang="ts">
import { computed, ref } from 'vue'
import { usePanelVersion } from '../composables/usePanelVersion'
import { t } from '../i18n'
import { bannerVisible, loadDismissed, saveDismissed } from '../utils/panelUpdate'
import Notice from './Notice.vue'

/** 顶栏下面的"有新版本"提示。关掉的是这一个版本：再出更新的版本时照样提示。版本由外壳（AppLayout）取，这里只读。 */
const { view } = usePanelVersion()

const dismissed = ref(loadDismissed())
const shown = computed(() => bannerVisible(view.value, dismissed.value))
function dismiss() {
  const v = view.value?.latest?.version ?? ''
  dismissed.value = v
  saveDismissed(v)
}
</script>

<template>
  <!-- 通栏：去掉圆角与左右边框；顶栏已有下边框，这里也不要上边框 -->
  <Notice v-if="shown" tone="info" closable class="rounded-none border-x-0 border-t-0" @close="dismiss">
    {{ t('panelVersion.banner', { latest: view?.latest?.version ?? '', current: view?.version ?? '' }) }}
    <router-link :to="{ name: 'home', query: { open: 'update' } }">{{ t('panelVersion.bannerLink') }}</router-link>
  </Notice>
</template>
