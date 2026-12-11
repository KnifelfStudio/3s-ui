import { panelRoute, type PanelLink } from './panelLinks'

// 模型的回答只认一小部分标记：段落、列表、粗体、代码和面板内链接。其余（外部链接、图片、HTML）一律原样当文字，
// 免得日志里混入的内容诱导模型给出钓鱼链接，或用图片地址把数据带出去。

export type Span = { type: 'text' | 'bold' | 'code'; text: string } | { type: 'link'; text: string; link: PanelLink }

export type Block =
  | { type: 'p'; spans: Span[] }
  /** start 只在编号不是从 1 开始时有。 */
  | { type: 'ul' | 'ol'; items: Span[][]; start?: number }
  | { type: 'code'; text: string }

// 行内：`代码`、[文字](地址)（前面带 ! 的是图片）、**粗体**。
const INLINE = /`([^`\n]+)`|(!?)\[([^[\]]*)\]\(([^()\s]*)\)|\*\*(.+?)\*\*/g
const PANEL_HREF = /^panel:([a-z-]+)(?:\/(\d+)(?:\/([a-z]+))?)?$/

function panelLink(href: string): PanelLink | null {
  const m = PANEL_HREF.exec(href)
  if (!m) return null
  const link: PanelLink = { target: m[1]!, ...(m[2] && { id: Number(m[2]) }), ...(m[3] && { tab: m[3] }) }
  return panelRoute(link) ? link : null
}

function inline(src: string): Span[] {
  const out: Span[] = []
  const text = (s: string) => {
    const last = out[out.length - 1]
    if (last?.type === 'text') last.text += s
    else if (s) out.push({ type: 'text', text: s })
  }
  let end = 0
  for (const m of src.matchAll(INLINE)) {
    const [whole, code, bang, label, href, bold] = m
    text(src.slice(end, m.index))
    end = m.index + whole.length
    if (code !== undefined) out.push({ type: 'code', text: code })
    else if (bold !== undefined) {
      // 粗体里有链接或代码时，保链接和代码，不保粗体。
      const inner = inline(bold)
      if (inner.every((s) => s.type === 'text')) out.push({ type: 'bold', text: bold })
      else inner.forEach((s) => (s.type === 'text' ? text(s.text) : out.push(s)))
    } else {
      const link = bang ? null : panelLink(href!)
      if (link) out.push({ type: 'link', text: label!, link })
      else text(whole)
    }
  }
  text(src.slice(end))
  return out
}

const ITEM = /^\s*(?:[-*]|(\d+)[.)])\s+(.*)$/

export function parseAnswer(src: string): Block[] {
  const blocks: Block[] = []
  const lines = src.split(/\r?\n/)
  let paragraph: string[] = []
  /** 正在收的列表；空行不结束它，别的内容才结束。 */
  let list: { type: 'ul' | 'ol'; items: string[]; start: number } | null = null

  const flush = () => {
    if (paragraph.length) blocks.push({ type: 'p', spans: inline(paragraph.join('\n')) })
    if (list) blocks.push({ type: list.type, items: list.items.map(inline), ...(list.start > 1 && { start: list.start }) })
    paragraph = []
    list = null
  }

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]!
    const item = ITEM.exec(line)
    const heading = /^#{1,6}\s+(.*)$/.exec(line)
    if (line.trim().startsWith('```')) {
      flush()
      const code: string[] = []
      while (++i < lines.length && !lines[i]!.trim().startsWith('```')) code.push(lines[i]!)
      blocks.push({ type: 'code', text: code.join('\n') })
    } else if (item) {
      const type = item[1] ? 'ol' : 'ul'
      if (paragraph.length || (list && list.type !== type)) flush()
      list ??= { type, items: [], start: Number(item[1] ?? 1) }
      list.items.push(item[2]!)
    } else if (heading) {
      flush()
      const spans = inline(heading[1]!)
      blocks.push({ type: 'p', spans: spans.map((s) => (s.type === 'text' ? { ...s, type: 'bold' } : s)) })
    } else if (!line.trim()) {
      if (paragraph.length) flush()
    } else if (list && /^\s/.test(line)) {
      list.items[list.items.length - 1] += ` ${line.trim()}`
    } else {
      if (list) flush()
      paragraph.push(line)
    }
  }
  flush()
  return blocks
}
