import { describe, expect, it } from 'vitest'
import { checkTemplate, formatTemplate } from './coreTemplate'

describe('checkTemplate', () => {
  it.each(['', '  ', '\n', '{}', '{"ntp":{}}'])('accepts %j', (text) => {
    expect(checkTemplate(text)).toBeNull()
  })

  it.each(['[]', '1', 'null', '"x"'])('rejects %j: not an object', (text) => {
    expect(checkTemplate(text)).toEqual({ kind: 'notObject' })
  })

  it('reports a syntax error with the parser message', () => {
    const p = checkTemplate('{bad')
    expect(p?.kind).toBe('syntax')
    expect(p && 'message' in p && p.message).toBeTruthy()
  })

  it.each(['inbounds', 'outbounds', 'endpoints'])('rejects the managed key %s', (key) => {
    expect(checkTemplate(`{"${key}":[]}`)).toEqual({ kind: 'managedKey', key })
  })
})

describe('formatTemplate', () => {
  it('indents with two spaces', () => {
    expect(formatTemplate('{"a":1,"b":[1,2]}')).toBe('{\n  "a": 1,\n  "b": [\n    1,\n    2\n  ]\n}')
  })

  it('leaves blank text empty', () => {
    expect(formatTemplate('  ')).toBe('')
  })

  it('throws on invalid JSON', () => {
    expect(() => formatTemplate('{bad')).toThrow(SyntaxError)
  })
})
