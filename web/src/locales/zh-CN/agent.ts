// 诊断助手的 AI 部分：设置卡片与对话。
export default {
  agent: {
    title: 'AI 对话',
    on: '已启用',
    off: '未配置',
    help: '配置一个兼容 OpenAI Chat Completions（带工具调用）的接口，就能在诊断助手里提问。它只能查看，不能修改任何配置。',
    privacy: '你的提问、查到的配置和打码后的日志会发给这个接口；管理员自己的域名和服务器公网 IP 会发给模型。凭据、私钥、订阅地址和用户访问的目标不会发出。',
    baseUrl: 'API 地址',
    baseUrlHint: '通常以 /v1 结尾',
    model: '模型',
    apiKey: 'API Key',
    apiKeyKept: '已保存，留空沿用',
    apiKeyNewHost: '换了地址，要重新填写 Key',
    apiKeyHint: '本地模型可以不填',
    saved: '已保存',
    clear: '清除',
    clearTitle: '清除 AI 设置？',
    clearHelp: 'API 地址、模型和 API Key 都会删掉，体检照常可用。',
  },
}
