/// <reference types="vitest/config" />
import { fileURLToPath } from 'node:url'
import tailwindcss from '@tailwindcss/vite'
import vue from '@vitejs/plugin-vue'
import { defineConfig, loadEnv } from 'vite'

export default defineConfig(({ mode }) => {
  // 仅开发用：面板路径可在设置里改，Vite 开发服务器需要知道它才能把 /api 转发到后端。
  // 先单独跑一次后端（make dev-server），从首次启动日志抄下路径（新库默认是 cantabox），再 PANEL_PATH=<路径> make dev。
  const env = loadEnv(mode, '.', 'PANEL_')
  const panelPath = env.PANEL_PATH
  const backend = `http://${env.PANEL_LISTEN || '127.0.0.1:9527'}`

  return {
    // 相对 base：同一份构建产物可以挂在任意任意面板路径下。
    // 后端在返回 index.html 时注入 <base href="/<路径>/">，深层路由下的相对资源路径才不会错位。
    base: './',
    plugins: [
      // 开发服务器的 index.html 没有后端注入的 <base>，base.ts 就拿页面地址当面板根，
      // 在 /routing/rules 这样的深层路由上刷新会错位。开发时前端挂在根路径，补一个 <base href="/">；
      // 只在 serve 时加，构建产物里不能有（后端自己注入，面板路径因部署而异）。
      {
        name: 'dev-base-href',
        apply: 'serve',
        transformIndexHtml: () => [{ tag: 'base', attrs: { href: '/' }, injectTo: 'head-prepend' }],
      },
      vue(),
      tailwindcss(),
    ],
    resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
    // 两个入口：面板（index.html）与订阅详情页（sub.html，后端在浏览器打开 /sub/<令牌> 时送出，资源从 /sub/<令牌>/assets/ 取）。
    // 公共代码拆成共享块，都在 assets/ 下。详情页的数据由后端注入，开发服务器上打开 sub.html 只会显示"不可用"：
    // 要看它就先 make build，再经后端（或这里转发的 /sub/）打开订阅地址。
    build: {
      rolldownOptions: {
        input: {
          main: fileURLToPath(new URL('./index.html', import.meta.url)),
          sub: fileURLToPath(new URL('./sub.html', import.meta.url)),
        },
      },
    },
    // vue-i18n 的编译期开关：只用组合式 API（去掉旧 API 的代码），生产环境不带 devtools。
    define: {
      __VUE_I18N_FULL_INSTALL__: true,
      __VUE_I18N_LEGACY_API__: false,
      __INTLIFY_PROD_DEVTOOLS__: false,
    },
    // 单元测试统一用中文断言（happy-dom 的 navigator.language 是 en-US），要测英文的用例自己切换。
    test: { setupFiles: ['src/test-setup.ts'] },
    server: panelPath
      ? {
          proxy: {
            '/api': {
              target: backend,
              rewrite: (path: string) => `/${panelPath}${path}`,
              // 后端把 cookie 限定在 /<路径>/ 下，而开发服务器上的请求路径没有这个前缀。
              cookiePathRewrite: '/',
            },
            // 订阅端点在面板路径之外，原样转发：没填面板对外地址时，开发页面上复制出的订阅地址也能用。
            '/sub/': { target: backend },
          },
        }
      : {},
  }
})
