import { existsSync, readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// 迁移到 shadcn-vue 之后的守卫：Arco 与旧样式层不该再回来。
// 防的是"复制旧代码时顺手带回来"：模板里的 <a-*>、Arco 的类与属性、旧共用类名、已删的依赖与文件。

const sources = Object.fromEntries(
  Object.entries(
    import.meta.glob(['./**/*.ts', './**/*.vue', '!./**/*.test.ts'], {
      query: '?raw',
      import: 'default',
      eager: true,
    }) as Record<string, string>,
  ).map(([path, src]) => [path.replace(/^\.\//, ''), src]),
)

const ARCO = [/@arco-design/, /<a-[a-z]/, /\.arco-/, /arco-theme/, /arco-primary/]

// 旧 app.css 的共用类。迁移后改用 Tailwind 工具类或组件，不该再出现。
const LEGACY_CLASSES = new Set([
  'page', 'stack', 'row', 'row--end', 'toolbar', 'toolbar__end', 'list-toolbar', 'field', 'field--sort', 'muted', 'dimmed',
  'card-grid', 'span-all', 'list-table', 'data-table', 'form-alert', 'switch-field', 'switch-line', 'dot', 'text-error',
  'text-warning', 'text-success', 'fill', 'break', 'icon-btn',
])

/** class="…" 按空白分词；:class="…" 取其中的字符串字面量（同样按空白分词）与对象写法里的裸键（{ dimmed: x }）。 */
export function classTokens(src: string): string[] {
  const tokens: string[] = []
  for (const [, dynamic, value] of src.matchAll(/(?<=\s)(:|v-bind:)?class="([^"]*)"/g)) {
    if (!dynamic) {
      tokens.push(...value.split(/\s+/))
      continue
    }
    for (const [, , literal] of value.matchAll(/(['"`])((?:(?!\1).)*)\1/g)) tokens.push(...literal.split(/\s+/))
    for (const [, key] of value.matchAll(/[{,]\s*([A-Za-z_][\w-]*)\s*:/g)) tokens.push(key)
  }
  return tokens
}

const usesArco = (src: string) => ARCO.some((re) => re.test(src))
const usesLegacyClass = (path: string, src: string) =>
  path.endsWith('.vue') && classTokens(src).some((t) => LEGACY_CLASSES.has(t))

describe('classTokens', () => {
  it('splits static classes on whitespace and matches whole tokens only', () => {
    expect(classTokens('<div class="flex-row  row\n gap-2">')).toEqual(['flex-row', 'row', 'gap-2'])
  })

  it('reads string literals and bare object keys from :class', () => {
    const src = `<i :class="{ dimmed: !ok, 'list-table': mobile }" /><b :class="x ? 'text-error' : undefined" />`
    expect(classTokens(src)).toEqual(['list-table', 'dimmed', 'text-error'])
  })

  it('ignores expression identifiers that only look like class names', () => {
    expect(classTokens(`<i :class="{ active: page === 1 }" />`)).toEqual(['active'])
  })
})

describe('Arco and legacy classes', () => {
  it('no source file uses Arco', () => {
    expect(Object.keys(sources).length).toBeGreaterThan(50)
    const found = Object.keys(sources).filter((p) => usesArco(sources[p]))
    expect(found, found.sort().join('\n')).toEqual([])
  })

  it('no source file uses the old shared classes', () => {
    const found = Object.keys(sources).filter((p) => usesLegacyClass(p, sources[p]))
    expect(found, found.sort().join('\n')).toEqual([])
  })

  it('package.json declares no Arco or auto-import plugin', () => {
    const pkg = JSON.parse(readFileSync(fileURLToPath(new URL('../package.json', import.meta.url)), 'utf8'))
    const names = Object.keys({ ...pkg.dependencies, ...pkg.devDependencies })
    const found = names.filter((n) => n.startsWith('@arco-design/') || n === 'unplugin-vue-components')
    expect(found).toEqual([])
  })

  it('the old theme, style and auto-import typing files are gone', () => {
    const found = ['theme', 'styles/app.css', 'components.d.ts'].filter((p) => existsSync(fileURLToPath(new URL(p, import.meta.url))))
    expect(found).toEqual([])
  })
})
