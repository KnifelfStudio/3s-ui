/**
 * 面板的根路径，如 "/k3j2…/"（始终以斜杠结尾）。
 *
 * 后端在 index.html 里注入了 <base href="/<面板路径>/">，所以 document.baseURI 就是面板根；
 * 路由的 history 基路径和 API 地址都由它推出，构建产物因此与具体路径无关。
 * 开发服务器上没有 <base>，baseURI 是页面自己的地址，根路径恰好是 "/"。
 */
export const basePath = new URL(document.baseURI).pathname.replace(/\/?$/, '/')
