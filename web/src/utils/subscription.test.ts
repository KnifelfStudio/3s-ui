import { describe, expect, it } from 'vitest'
import { formatUrl } from './subscription'

describe('formatUrl', () => {
  it.each([
    ['https://a.example/p/sub/tok', 'clash', 'https://a.example/p/sub/tok?format=clash'],
    ['https://a.example/p/sub/tok?x=1', 'sing-box', 'https://a.example/p/sub/tok?x=1&format=sing-box'],
    ['https://a.example/p/sub/tok?format=v2ray&x=1', 'clash', 'https://a.example/p/sub/tok?format=clash&x=1'], // 替换而不是重复
    ['https://a.example:8443/sub/tok#frag', 'v2ray', 'https://a.example:8443/sub/tok?format=v2ray#frag'],
  ])('%s + %s', (base, format, want) => {
    expect(formatUrl(base, format)).toBe(want)
  })
})
