import { describe, expect, it } from 'vitest'

// 界面文案只能来自语言文件（6.6）：扫描 src 下的源码（测试与 locales 目录除外），去掉注释后不许再有汉字，
// 免得以后又把中文写死在组件里、切到英文时漏掉。注释里的中文照常写（约定：注释说明“为什么”，用中文）。

const sources = import.meta.glob(['../**/*.ts', '../**/*.vue', '!../**/*.test.ts', '!./**'], {
  query: '?raw',
  import: 'default',
  eager: true,
}) as Record<string, string>

const HAN = /[㐀-鿿]/

// 可能出现在正则字面量之前的字符：此时的 / 是正则的开头，而不是除号。
const REGEX_PREFIX = /[(,=:[!&|?{};+\-*%<>~^]$|^$|\breturn$|\btypeof$/

/** 把 JS/TS 源码里的注释换成空白（保留换行，行号不变），字符串、模板字符串与正则原样保留。 */
export function stripComments(src: string): string {
  let out = ''
  let i = 0
  // 模板字符串里的 ${...} 可以嵌套：栈里记着每层 ${ 打开时的花括号深度。
  const templates: number[] = []
  let depth = 0
  const blank = (s: string) => s.replace(/[^\n]/g, ' ')
  while (i < src.length) {
    const c = src[i]
    const next = src[i + 1]
    if (c === '/' && next === '/') {
      const end = src.indexOf('\n', i)
      const stop = end === -1 ? src.length : end
      out += blank(src.slice(i, stop))
      i = stop
    } else if (c === '/' && next === '*') {
      const end = src.indexOf('*/', i + 2)
      const stop = end === -1 ? src.length : end + 2
      out += blank(src.slice(i, stop))
      i = stop
    } else if (c === "'" || c === '"') {
      let j = i + 1
      while (j < src.length && src[j] !== c && src[j] !== '\n') j += src[j] === '\\' ? 2 : 1
      out += src.slice(i, j + 1)
      i = j + 1
    } else if (c === '`' || (c === '}' && templates.length > 0 && templates[templates.length - 1] === depth)) {
      if (c === '}') templates.pop()
      let j = i + 1
      while (j < src.length && src[j] !== '`' && !(src[j] === '$' && src[j + 1] === '{')) j += src[j] === '\\' ? 2 : 1
      if (src[j] === '$') {
        templates.push(depth)
        out += src.slice(i, j + 2)
        i = j + 2
      } else {
        out += src.slice(i, j + 1)
        i = j + 1
      }
    } else if (c === '/' && REGEX_PREFIX.test(out.trimEnd())) {
      let j = i + 1
      let inClass = false
      while (j < src.length && src[j] !== '\n' && (inClass || src[j] !== '/')) {
        if (src[j] === '\\') j++
        else if (src[j] === '[') inClass = true
        else if (src[j] === ']') inClass = false
        j++
      }
      out += src.slice(i, j + 1)
      i = j + 1
    } else {
      if (c === '{') depth++
      if (c === '}') depth--
      out += c
      i++
    }
  }
  return out
}

/** .vue：模板去掉 HTML 注释，脚本去掉 JS 注释，样式不看。 */
export function stripVue(src: string): string {
  return src
    .replace(/<!--[\s\S]*?-->/g, (m) => m.replace(/[^\n]/g, ' '))
    .replace(/(<script[^>]*>)([\s\S]*?)(<\/script>)/g, (_, open, body, close) => open + stripComments(body) + close)
    .replace(/(<style[^>]*>)([\s\S]*?)(<\/style>)/g, (_, open, body, close) => open + body.replace(/[^\n]/g, ' ') + close)
}

describe('hard-coded Chinese', () => {
  it('stripComments keeps strings and drops comments', () => {
    const code = [
      "const a = '中' // 注释",
      '/* 块注释 */ const b = `x${"文"}y` /* 又一个 */',
      "const re = /^https?:\\/\\//; const c = '字'",
      'const d = 1 / 2 // 除法后的注释',
    ].join('\n')
    const kept = stripComments(code)
    expect(kept).toContain("'中'")
    expect(kept).toContain('"文"')
    expect(kept).toContain("'字'")
    expect(kept).not.toMatch(/注释|块|又一个|除法/)
    expect(kept.split('\n')).toHaveLength(4)
  })

  it('no Chinese outside comments and locales', () => {
    expect(Object.keys(sources).length).toBeGreaterThan(50)
    const found: string[] = []
    for (const [path, src] of Object.entries(sources)) {
      const code = path.endsWith('.vue') ? stripVue(src) : stripComments(src)
      code.split('\n').forEach((line, n) => {
        if (HAN.test(line)) found.push(`${path.replace('../', 'src/')}:${n + 1}: ${line.trim()}`)
      })
    }
    expect(found, found.join('\n')).toEqual([])
  })
})
