// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { pageSubscriptionUrl, readSubPageData } from './data'

const page = (inner: string) => new DOMParser().parseFromString(`<html><head>${inner}</head><body></body></html>`, 'text/html')

describe('readSubPageData', () => {
  it('reads the data the panel injected', () => {
    const doc = page('<script type="application/json" id="sub-data">{"name":"a\\u003c/script\\u003e","state":"active","used_bytes":3}</script>')
    expect(readSubPageData(doc)).toMatchObject({ name: 'a</script>', state: 'active', used_bytes: 3 })
  })

  // 开发服务器、面板路径下直接打开的 sub.html 都没有注入数据：页面要能说"不可用"，而不是抛错白屏。
  it('returns null without injected data or with broken data', () => {
    expect(readSubPageData(page(''))).toBeNull()
    expect(readSubPageData(page('<script type="application/json" id="sub-data">{not json</script>'))).toBeNull()
  })
})

it('pageSubscriptionUrl drops the trailing slash of the injected <base>', () => {
  expect(pageSubscriptionUrl('http://h:9527/sub/abc/')).toBe('http://h:9527/sub/abc')
})
