/**
 * utils 里的状态函数返回语义色名（success、warning、error……），
 * 这里是它们到类名与图表色的唯一映射：页面不直接写色名，换设计系统时只改这一处。
 */

type Tone = 'success' | 'warning' | 'error' | 'info' | 'primary' | 'tertiary' | 'secondary' | 'default'

interface ToneClasses {
  /** 边框、浅底、文字三件套：给 Badge 与 Notice。 */
  surface: string
  /** 8px 小圆点的背景。 */
  dot: string
  /** 只有文字色。 */
  text: string
}

// 类名必须是完整字面量：Tailwind 靠扫描源码生成样式，拼接出来的类名不会被生成。
// success、warning 取 Tailwind 默认调色板（官方主题没有这两个语义色），亮色用深一档保证文字对比度；
// error、info 用官方令牌，令牌自己随 html.dark 切换，不必再写 dark:。
const success: ToneClasses = {
  surface: 'border-emerald-600/30 bg-emerald-500/10 text-emerald-700 dark:border-emerald-400/30 dark:text-emerald-400',
  dot: 'bg-emerald-500',
  text: 'text-emerald-700 dark:text-emerald-400',
}
const warning: ToneClasses = {
  surface: 'border-amber-600/30 bg-amber-500/10 text-amber-700 dark:border-amber-400/30 dark:text-amber-400',
  dot: 'bg-amber-500',
  text: 'text-amber-700 dark:text-amber-400',
}
const error: ToneClasses = {
  surface: 'border-destructive/30 bg-destructive/10 text-destructive',
  dot: 'bg-destructive',
  text: 'text-destructive',
}
const info: ToneClasses = {
  surface: 'border-primary/30 bg-primary/10 text-primary',
  dot: 'bg-primary',
  text: 'text-primary',
}
const muted: ToneClasses = {
  surface: 'border-border bg-muted text-muted-foreground',
  dot: 'bg-muted-foreground',
  text: 'text-muted-foreground',
}

const TONES: Record<Tone, ToneClasses> = {
  success,
  warning,
  error,
  info,
  primary: info,
  tertiary: muted,
  secondary: muted,
  default: muted,
}

// hasOwn：免得 "constructor" 这类原型链上的名字被当成语义色。
function classesOf(tone: string | undefined): ToneClasses {
  return tone !== undefined && Object.hasOwn(TONES, tone) ? TONES[tone as Tone] : TONES.default
}

/** 语义色名 → 边框、浅底、文字三件套；没有（或认不出）的是中性的 muted。 */
export const toneSurfaceClass = (tone?: string): string => classesOf(tone).surface

/** 语义色名 → 8px 小圆点的背景类。 */
export const toneDotClass = (tone?: string): string => classesOf(tone).dot

/** 语义色名 → 只有文字色的类。 */
export const toneTextClass = (tone?: string): string => classesOf(tone).text

/** 行内的危险操作（断开、删除）：幽灵按钮配 destructive 文字与悬停底色，给 Button variant="ghost" 用。 */
export const dangerGhostClass = 'text-destructive hover:bg-destructive/10 hover:text-destructive dark:hover:bg-destructive/20'

// 图表里一层的颜色：utils/trafficHistory 给的是语义角色名，这里是它们到 Tailwind 调色板 500 号色的映射；
// "outline" 是"其他"这种中性层。不用官方的 --chart-1…5：中性主题里它们是一组灰阶，叠在暗色卡片上会看不见。
// Tailwind 会扫源码里的 var(--color-…) 并输出对应的调色板变量（构建后核对过，无需 @theme static）；换成别的色时要重新核对。
const CHART_COLORS: Record<string, string> = {
  primary: 'var(--color-blue-500)',
  info: 'var(--color-emerald-500)',
  tertiary: 'var(--color-violet-500)',
  secondary: 'var(--color-cyan-500)',
  warning: 'var(--color-amber-500)',
  outline: 'var(--muted-foreground)',
}

/** 图表层的角色名 → CSS 颜色；认不出的是中性色。 */
export function chartColor(role: string): string {
  return Object.hasOwn(CHART_COLORS, role) ? CHART_COLORS[role] : CHART_COLORS.outline
}
