<script setup lang="ts">
// 出站、路由规则、DNS 三页共用的"核心没装"提示：没装核心时写入只落库（见 core.Manager.Apply），页面照常能改，但不会生效，要说清楚。
// 挂载时读一次 `GET /core`、不轮询：装核心在总览做，回到这些页面时会重新挂载。读不到状态时不提示，页面自己会显示读取失败。
import { onMounted, ref } from 'vue'
import { getCoreStatus } from '../api/core'
import { t } from '../i18n'
import Notice from './Notice.vue'

const notInstalled = ref(false)
onMounted(async () => {
  try {
    notInstalled.value = (await getCoreStatus()).state === 'not_installed'
  } catch {
    notInstalled.value = false
  }
})
</script>

<template>
  <Notice v-if="notInstalled" tone="info">
    <i18n-t keypath="routing.notInstalled" tag="span" scope="global">
      <template #link>
        <router-link :to="{ name: 'home', query: { open: 'versions' } }" class="underline underline-offset-4">{{ t('routing.coreVersionsLink') }}</router-link>
      </template>
    </i18n-t>
  </Notice>
</template>
