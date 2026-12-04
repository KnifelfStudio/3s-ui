// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from 'vitest'
import { setLocale } from '../i18n'
import { ApiError } from './client'
import { errorText } from './errors'

// 路由三页（5.6）的错误：后端 route 包的原话（英文）在这里变成说清楚原因与下一步的中文。原话改了，这里就要跟着改。
describe('errorText', () => {
  it.each([
    [400, 'invalid_input', 'outbounds would form a loop: a -> b -> a', '这样会形成循环引用：a -> b -> a。去掉环上的一处引用再保存'],
    [400, 'invalid_input', "DNS servers would resolve each other's addresses in a loop: x -> x", '这样会形成循环引用：x -> x。去掉环上的一处引用再保存'],
    [400, 'invalid_input', 'port must be between 1 and 65535', '输入无效：port must be between 1 and 65535'],
    [409, 'conflict', 'an outbound tagged "up" already exists', '标签「up」已被占用，换一个'],
    [409, 'conflict', 'a DNS server tagged "cf" already exists', '标签「cf」已被占用，换一个'],
    [
      409,
      'conflict',
      'outbound "up" is used by route rule 2 ("ai"), the final outbound; remove those references first',
      '「up」还在被引用，不能删除或改名。先把引用它的地方改到别处：route rule 2 ("ai"), the final outbound',
    ],
    [409, 'conflict', 'DNS server "cf" is used by the final DNS server; remove those references first', '「cf」还在被引用，不能删除或改名。先把引用它的地方改到别处：the final DNS server'],
    [409, 'conflict', 'port 443 is already used by inbound "a"', '与已有内容冲突：port 443 is already used by inbound "a"'],
    [422, 'config_rejected', 'unknown field', 'sing-box 拒绝了这份配置，改动没有生效。sing-box 的原话：unknown field'],
    [403, 'session_required', '', '此操作只能在登录状态下进行，不能使用 API Token'],
    [502, 'warp_unreachable', 'dial tcp: timeout', '连不上 Cloudflare 的注册接口：dial tcp: timeout。可以在本机用 wgcf 等工具生成配置，再用「手动导入配置」'],
    [500, 'internal', 'internal error', '服务器内部错误，原因见面板日志'],
    [400, 'bad_request', 'x', '请求格式不对，请刷新页面后重试'],
    [418, 'teapot', 'x', '请求失败（418 teapot）'],
  ])('%i %s %s', (status, code, message, want) => {
    expect(errorText(new ApiError(status, code, message))).toBe(want)
  })

  it('不是 ApiError 时给笼统的说明', () => {
    expect(errorText(new Error('x'))).toBe('发生未知错误')
  })
})

describe('errorText in English', () => {
  afterEach(() => setLocale('zh-CN'))

  it.each([
    [400, 'invalid_input', 'outbounds would form a loop: a -> b -> a', 'This would create a reference loop: a -> b -> a. Remove one reference in the loop and save again'],
    [409, 'conflict', 'an outbound tagged "up" already exists', 'The tag "up" is already taken. Choose another'],
    [
      409,
      'conflict',
      'outbound "up" is used by the final outbound; remove those references first',
      '"up" is still referenced, so it cannot be deleted or renamed. Point these elsewhere first: the final outbound',
    ],
    [409, 'conflict', 'port 443 is already used by inbound "a"', 'Conflicts with existing data: port 443 is already used by inbound "a"'],
    [422, 'config_rejected', 'unknown field', 'sing-box rejected the configuration, so the change was not applied. sing-box said: unknown field'],
    [418, 'teapot', 'x', 'Request failed (418 teapot)'],
  ])('%i %s %s', (status, code, message, want) => {
    setLocale('en')
    expect(errorText(new ApiError(status, code, message))).toBe(want)
  })

  it('pluralizes the wait', () => {
    setLocale('en')
    expect(errorText(new ApiError(429, 'rate_limited', '', 60))).toBe('Too many attempts. Try again in 1 minute')
    expect(errorText(new ApiError(429, 'rate_limited', '', 900))).toBe('Too many attempts. Try again in 15 minutes')
    setLocale('zh-CN')
    expect(errorText(new ApiError(429, 'rate_limited', '', 900))).toBe('尝试过于频繁，请 15 分钟后再试')
  })
})
