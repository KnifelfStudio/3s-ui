<script setup lang="ts">
// 节点网络背景：一张缓慢漂移的节点网络（对应"一堆代理节点"），登录页铺满全屏，后台外壳铺在内容区顶部。
// 距离近的节点连线、线随距离渐隐；不时有光点沿连线跑过（对应流量）；鼠标是一个会和附近节点连线的节点。
// calm：只漂移，没有光点与鼠标连线——后台是干活的地方，背景不该跟着鼠标动、也不该抢数据的眼。
// 颜色取自主题令牌（--aurora-*、--foreground），切换亮暗主题时重新读取。
// 偏好减弱动效时只画一帧静态图。
import { onBeforeUnmount, onMounted, ref } from 'vue'

const props = defineProps<{ calm?: boolean }>()

interface Node {
  x: number
  y: number
  vx: number
  vy: number
  r: number
  /** 节点颜色在调色板里的序号。 */
  hue: 0 | 1 | 2
}
interface Pulse {
  from: Node
  to: Node
  /** 0..1，沿连线走到哪了。 */
  t: number
}

const LINK = 210 // 连线的最大距离，px
const MOUSE_LINK = 240
const canvas = ref<HTMLCanvasElement | null>(null)

let stop = () => {}
onMounted(() => {
  const el = canvas.value
  const ctx = el?.getContext?.('2d')
  if (!el || !ctx) return // 测试环境（happy-dom）没有 canvas
  stop = run(el, ctx)
})
onBeforeUnmount(() => stop())

function run(el: HTMLCanvasElement, ctx: CanvasRenderingContext2D): () => void {
  const reduceMotion = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false
  let w = 0
  let h = 0
  let nodes: Node[] = []
  let pulses: Pulse[] = []
  let links: [Node, Node][] = []
  let mouse: { x: number; y: number } | null = null
  let palette = readPalette()
  let raf = 0
  let last = 0
  let spawnIn = 0

  function readPalette() {
    const css = getComputedStyle(document.documentElement)
    const get = (name: string) => css.getPropertyValue(name).trim()
    return { colors: [get('--aurora-a'), get('--aurora-b'), get('--aurora-c')], line: get('--foreground') }
  }

  function resize() {
    const dpr = Math.min(window.devicePixelRatio || 1, 2)
    w = el.clientWidth
    h = el.clientHeight
    el.width = w * dpr
    el.height = h * dpr
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
    // 节点数跟面积走：大屏不稀、小屏不挤。
    const count = Math.max(24, Math.min(160, Math.round((w * h) / 9000)))
    nodes = Array.from({ length: count }, () => {
      const angle = Math.random() * Math.PI * 2
      const speed = 8 + Math.random() * 16 // px/s
      return {
        x: Math.random() * w,
        y: Math.random() * h,
        vx: Math.cos(angle) * speed,
        vy: Math.sin(angle) * speed,
        r: 1.2 + Math.random() * 1.6,
        hue: Math.floor(Math.random() * 3) as 0 | 1 | 2,
      }
    })
    pulses = []
    draw()
  }

  function step(dt: number) {
    for (const n of nodes) {
      n.x += n.vx * dt
      n.y += n.vy * dt
      // 出界就从对侧回来，网络不会因为节点漂走而变空。
      if (n.x < -20) n.x = w + 20
      else if (n.x > w + 20) n.x = -20
      if (n.y < -20) n.y = h + 20
      else if (n.y > h + 20) n.y = -20
    }
    spawnIn -= dt
    if (!props.calm && spawnIn <= 0 && links.length > 0) {
      const [from, to] = links[Math.floor(Math.random() * links.length)]
      pulses.push({ from, to, t: 0 })
      spawnIn = 0.35 + Math.random() * 0.5
    }
    for (const p of pulses) p.t += dt * 0.9
    pulses = pulses.filter((p) => p.t < 1)
  }

  function draw() {
    ctx.clearRect(0, 0, w, h)
    links = []
    ctx.lineWidth = 1
    ctx.strokeStyle = palette.line
    for (let i = 0; i < nodes.length; i++) {
      for (let j = i + 1; j < nodes.length; j++) {
        const a = nodes[i]
        const b = nodes[j]
        const d = Math.hypot(a.x - b.x, a.y - b.y)
        if (d > LINK) continue
        links.push([a, b])
        ctx.globalAlpha = (1 - d / LINK) * 0.34
        ctx.beginPath()
        ctx.moveTo(a.x, a.y)
        ctx.lineTo(b.x, b.y)
        ctx.stroke()
      }
    }

    if (mouse) {
      ctx.strokeStyle = palette.colors[2]
      for (const n of nodes) {
        const d = Math.hypot(n.x - mouse.x, n.y - mouse.y)
        if (d > MOUSE_LINK) continue
        ctx.globalAlpha = (1 - d / MOUSE_LINK) * 0.55
        ctx.beginPath()
        ctx.moveTo(mouse.x, mouse.y)
        ctx.lineTo(n.x, n.y)
        ctx.stroke()
      }
    }

    for (const n of nodes) {
      ctx.fillStyle = palette.colors[n.hue]
      ctx.globalAlpha = 0.22 // 光晕
      ctx.beginPath()
      ctx.arc(n.x, n.y, n.r * 3.5, 0, Math.PI * 2)
      ctx.fill()
      ctx.globalAlpha = 0.85
      ctx.beginPath()
      ctx.arc(n.x, n.y, n.r, 0, Math.PI * 2)
      ctx.fill()
    }

    // 光点：带一小段拖尾，沿着两端节点的当前位置走（节点在漂，所以按实时位置插值）。
    ctx.lineCap = 'round'
    for (const p of pulses) {
      const at = (t: number) => ({ x: p.from.x + (p.to.x - p.from.x) * t, y: p.from.y + (p.to.y - p.from.y) * t })
      const head = at(p.t)
      const tail = at(Math.max(0, p.t - 0.18))
      ctx.strokeStyle = palette.colors[2]
      ctx.fillStyle = palette.colors[2]
      ctx.lineWidth = 1.6
      ctx.globalAlpha = 0.8
      ctx.beginPath()
      ctx.moveTo(tail.x, tail.y)
      ctx.lineTo(head.x, head.y)
      ctx.stroke()
      ctx.globalAlpha = 0.25
      ctx.beginPath()
      ctx.arc(head.x, head.y, 6, 0, Math.PI * 2)
      ctx.fill()
      ctx.globalAlpha = 1
      ctx.beginPath()
      ctx.arc(head.x, head.y, 1.8, 0, Math.PI * 2)
      ctx.fill()
    }
    ctx.globalAlpha = 1
  }

  function frame(now: number) {
    // 标签页回到前台时 dt 会很大，截一下免得节点瞬移。
    const dt = Math.min((now - last) / 1000, 0.05)
    last = now
    step(dt)
    draw()
    raf = requestAnimationFrame(frame)
  }

  const onMove = (e: PointerEvent) => (mouse = { x: e.clientX, y: e.clientY })
  const onLeave = () => (mouse = null)
  const ro = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(resize)
  // 主题切换改的是 <html> 的 class：重新读颜色，静态模式下顺便重画。
  const mo = new MutationObserver(() => {
    palette = readPalette()
    if (reduceMotion) draw()
  })

  resize()
  ro?.observe(el)
  mo.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] })
  if (!reduceMotion) {
    // 鼠标坐标直接当画布坐标用：只有铺满视口的登录页才对得上，calm 本来也不要鼠标。
    if (!props.calm) {
      window.addEventListener('pointermove', onMove)
      document.addEventListener('pointerleave', onLeave)
    }
    last = performance.now()
    raf = requestAnimationFrame(frame)
  }

  return () => {
    cancelAnimationFrame(raf)
    ro?.disconnect()
    mo.disconnect()
    window.removeEventListener('pointermove', onMove)
    document.removeEventListener('pointerleave', onLeave)
  }
}
</script>

<template>
  <canvas ref="canvas" aria-hidden="true" class="pointer-events-none absolute inset-0 size-full" />
</template>
