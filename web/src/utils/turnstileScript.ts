/** Cloudflare Turnstile 组件脚本里我们用到的那一小部分接口。 */
export interface TurnstileApi {
  render(
    el: HTMLElement,
    options: {
      sitekey: string
      theme: 'dark' | 'light'
      callback: (token: string) => void
      'expired-callback': () => void
      'error-callback': () => void
    },
  ): string
  reset(widgetId: string): void
  remove(widgetId: string): void
}

declare global {
  interface Window {
    turnstile?: TurnstileApi
  }
}

const SRC = 'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit'

let loading: Promise<TurnstileApi> | null = null

/** 加载一次脚本并返回它的接口；失败（如 Cloudflare 被墙）时下次调用重试。 */
export function loadTurnstile(): Promise<TurnstileApi> {
  if (window.turnstile) return Promise.resolve(window.turnstile)
  loading ??= new Promise<TurnstileApi>((resolve, reject) => {
    const script = document.createElement('script')
    script.src = SRC
    script.async = true
    script.onload = () => (window.turnstile ? resolve(window.turnstile) : reject(new Error('turnstile missing')))
    script.onerror = () => {
      script.remove()
      reject(new Error('turnstile script failed to load'))
    }
    document.head.append(script)
  }).catch((e) => {
    loading = null
    throw e
  })
  return loading
}
