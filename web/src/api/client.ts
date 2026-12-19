import { basePath } from '../base'

/** 后端统一的错误形状 { error: { code, message } } 对应的异常。status 为 0 表示没有收到响应。 */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    /** 429 时服务端给出的等待秒数（Retry-After）。 */
    readonly retryAfter?: number,
  ) {
    super(message)
    this.name = 'ApiError'
  }
}

let onUnauthorized: (() => void) | undefined
let holdUnauthorized = false

/** 注册"会话失效"的全局处理（清登录状态并跳转登录页）。任何接口返回 unauthorized 都会触发。 */
export function setUnauthorizedHandler(handler: () => void) {
  onUnauthorized = handler
}

/**
 * 暂缓或恢复"会话失效"的全局处理：暂缓期间 401 照常抛给调用方，只是不跳登录页。
 * 备份导入成功后面板已重启、旧会话必然失效，页面在显示"怎么重新登录"，不能被后台轮询的 401 冲掉。
 */
export function setUnauthorizedHold(hold: boolean) {
  holdUnauthorized = hold
}

export interface RequestOptions {
  /** 401 是这个请求预期的答案之一（如探测会话），不触发全局的"会话失效"处理。 */
  expectUnauthorized?: boolean
  /** 额外的请求头（如日志流的 Last-Event-ID）。 */
  headers?: Record<string, string>
  signal?: AbortSignal
}

/**
 * 调用后端 API。path 相对 /api/v1/，不要带前导斜杠。
 * 会改变状态的请求一律带 Content-Type: application/json，后端以此作为 CSRF 防护。
 */
export async function request<T>(method: string, path: string, body?: unknown, opts: RequestOptions = {}): Promise<T> {
  const res = await send(method, path, body, opts)
  if (res.status === 204) return undefined as T
  return (await res.json().catch(() => null)) as T
}

/** 与 request 相同，但响应是文件：返回内容与 Content-Disposition 头（文件名在里面）。 */
export async function download(method: string, path: string, body?: unknown): Promise<{ blob: Blob; disposition: string }> {
  const res = await send(method, path, body)
  return { blob: await res.blob(), disposition: res.headers.get('Content-Disposition') ?? '' }
}

/**
 * 上传 multipart/form-data（文件）。不设 Content-Type，由浏览器带上分隔符；这是 JSON 约定的唯一例外，
 * 后端只在上传端点接受它（那里改要求自定义的 X-Requested-With 头挡住 CSRF）。
 */
export async function upload<T>(path: string, form: FormData): Promise<T> {
  const res = await send('POST', path, form)
  return (await res.json().catch(() => null)) as T
}

/**
 * GET 一个流式响应（SSE），返回还没读的 Response，由调用方读 body。用 fetch 而不是 EventSource：
 * EventSource 拿不到状态码（分不清会话过期与断网），也不能自己设 Last-Event-ID。错误与 request 一样抛 ApiError、401 一样回登录页。
 */
export function stream(path: string, opts: RequestOptions = {}): Promise<Response> {
  return send('GET', path, undefined, { ...opts, headers: { Accept: 'text/event-stream', ...opts.headers } })
}

/** POST 一个流式响应（诊断助手的对话），其余同 stream。 */
export function postStream(path: string, body: unknown, signal: AbortSignal): Promise<Response> {
  return send('POST', path, body, { signal, headers: { Accept: 'text/event-stream' } })
}

async function send(method: string, path: string, body?: unknown, opts: RequestOptions = {}): Promise<Response> {
  const init: RequestInit = { method, headers: { Accept: 'application/json', ...opts.headers }, signal: opts.signal }
  if (body instanceof FormData) {
    init.body = body
    ;(init.headers as Record<string, string>)['X-Requested-With'] = 'cantabox'
  } else if (method !== 'GET' && method !== 'HEAD') {
    ;(init.headers as Record<string, string>)['Content-Type'] = 'application/json'
    init.body = JSON.stringify(body ?? {})
  }

  let res: Response
  try {
    res = await fetch(`${basePath}api/v1/${path}`, init)
  } catch (e) {
    if (opts.signal?.aborted) throw e // 调用方自己取消的，不是网络错误
    throw new ApiError(0, 'network', 'network error')
  }
  if (res.ok) return res

  const data = await res.json().catch(() => null)
  const retryAfter = Number(res.headers.get('Retry-After')) || undefined
  const err = new ApiError(res.status, data?.error?.code ?? 'unknown', data?.error?.message ?? res.statusText, retryAfter)
  if (err.code === 'unauthorized' && !opts.expectUnauthorized && !holdUnauthorized) onUnauthorized?.()
  throw err
}
