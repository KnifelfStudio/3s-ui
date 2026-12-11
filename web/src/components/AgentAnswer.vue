<script setup lang="ts">
import { computed } from 'vue'
import { useRouter } from 'vue-router'
import { Button } from '@/components/ui/button'
import { parseAnswer } from '../utils/answer'
import { panelRoute, type PanelLink } from '../utils/panelLinks'

const props = defineProps<{ text: string }>()
/** 点了跳转链接：手机上外层据此收起抽屉。 */
const emit = defineEmits<{ navigate: [] }>()

const router = useRouter()
const blocks = computed(() => parseAnswer(props.text))

function go(link: PanelLink) {
  const to = panelRoute(link)
  if (!to) return
  emit('navigate')
  void router.push(to)
}
</script>

<template>
  <!-- 模型的文字只经插值显示，不用 v-html -->
  <div class="flex flex-col gap-2 text-sm wrap-anywhere">
    <template v-for="(b, i) in blocks" :key="i">
      <pre v-if="b.type === 'code'" class="bg-muted overflow-x-auto rounded-md p-2 text-xs"><code>{{ b.text }}</code></pre>
      <!-- 段落就是只有一行的"列表"：行内内容的写法只写一遍 -->
      <component
        :is="b.type === 'p' ? 'div' : b.type"
        v-else
        :start="b.type === 'ol' ? b.start : undefined"
        :class="{ 'flex list-disc flex-col gap-1 pl-5': b.type === 'ul', 'flex list-decimal flex-col gap-1 pl-5': b.type === 'ol' }"
      >
        <component :is="b.type === 'p' ? 'p' : 'li'" v-for="(row, j) in b.type === 'p' ? [b.spans] : b.items" :key="j" :class="{ 'whitespace-pre-line': b.type === 'p' }">
          <template v-for="(s, k) in row" :key="k">
            <strong v-if="s.type === 'bold'">{{ s.text }}</strong>
            <code v-else-if="s.type === 'code'" class="bg-muted rounded px-1">{{ s.text }}</code>
            <!-- 常显下划线：主题的链接色与正文几乎一样，不画出来看不出能点 -->
            <Button v-else-if="s.type === 'link'" type="button" variant="link" class="h-auto p-0 align-baseline whitespace-normal underline underline-offset-4" @click="go(s.link)">{{ s.text }}</Button>
            <template v-else>{{ s.text }}</template>
          </template>
        </component>
      </component>
    </template>
  </div>
</template>
