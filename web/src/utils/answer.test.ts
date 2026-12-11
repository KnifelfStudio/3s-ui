import { describe, expect, it } from 'vitest'
import { parseAnswer, type Span } from './answer'

const spans = (src: string) => (parseAnswer(src)[0] as { spans: Span[] }).spans

describe('parseAnswer', () => {
  it('keeps panel links', () => {
    expect(spans('[打开](panel:edit-inbound/3/security)')).toEqual([
      { type: 'link', text: '打开', link: { target: 'edit-inbound', id: 3, tab: 'security' } },
    ])
    expect(spans('**[证书](panel:certs)**')).toEqual([{ type: 'link', text: '证书', link: { target: 'certs' } }])
  })

  it.each([
    '[x](https://evil.test/?d=1)',
    '![x](https://evil.test/p.png)',
    '![x](panel:certs)',
    '[x](javascript:alert(1))',
    '[x](panel:nowhere)',
    '[x](panel:edit-inbound)',
    '<img src=x onerror=alert(1)>',
  ])('shows %s as plain text', (src) => {
    expect(spans(src)).toEqual([{ type: 'text', text: src }])
  })

  it('splits blocks', () => {
    expect(parseAnswer('a **b** `c`\n\n- d\n- e\n\n1. f\n\n```\n[g](panel:certs)\n```')).toEqual([
      { type: 'p', spans: [{ type: 'text', text: 'a ' }, { type: 'bold', text: 'b' }, { type: 'text', text: ' ' }, { type: 'code', text: 'c' }] },
      { type: 'ul', items: [[{ type: 'text', text: 'd' }], [{ type: 'text', text: 'e' }]] },
      { type: 'ol', items: [[{ type: 'text', text: 'f' }]] },
      { type: 'code', text: '[g](panel:certs)' },
    ])
  })

  it('turns a heading into a bold paragraph and an unclosed fence into code', () => {
    expect(parseAnswer('### 原因\n```json\n{"a": 1}')).toEqual([
      { type: 'p', spans: [{ type: 'bold', text: '原因' }] },
      { type: 'code', text: '{"a": 1}' },
    ])
  })

  // 模型常在编号步骤之间插代码块或空行：编号不能每次从 1 重来。
  it('keeps the numbering of an interrupted list', () => {
    expect(parseAnswer('1. a\n\n2. b\n```\nx\n```\n3. c')).toEqual([
      { type: 'ol', items: [[{ type: 'text', text: 'a' }], [{ type: 'text', text: 'b' }]] },
      { type: 'code', text: 'x' },
      { type: 'ol', start: 3, items: [[{ type: 'text', text: 'c' }]] },
    ])
  })
})
