import type zh from '../zh-CN/agent'

export default {
  agent: {
    title: 'AI chat',
    on: 'Enabled',
    off: 'Not configured',
    help: 'Set up an OpenAI-compatible Chat Completions endpoint (with tool calling) to ask questions in the assistant. It can only read; it cannot change any setting.',
    privacy: 'Your questions, the configuration it looks up and redacted logs are sent to this endpoint. Your own domain names and the server’s public IP are sent to the model. Credentials, private keys, subscription URLs and users’ destinations are not.',
    baseUrl: 'API address',
    baseUrlHint: 'Usually ends with /v1',
    model: 'Model',
    apiKey: 'API key',
    apiKeyKept: 'Saved; leave empty to keep it',
    apiKeyNewHost: 'The address changed: enter the key again',
    apiKeyHint: 'Local models may not need one',
    saved: 'Saved',
    clear: 'Clear',
    clearTitle: 'Clear the AI settings?',
    clearHelp: 'The API address, model and API key are deleted. Health checks keep working.',
  },
} satisfies typeof zh
