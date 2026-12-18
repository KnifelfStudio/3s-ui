// 后端目录里的文字（出站与 DNS 服务器的字段定义、路由条件、通知类型与通道、备份目标、预设分流模板的名字）由服务端给出，是中文。
// 这里按 id 给出英文；没有的键（后端新增的类型、字段，或本来就不是中文的标签）退回服务端原文，见 utils/backendText.ts。
// 值是普通字符串，不经 vue-i18n 编译，所以 @ 与花括号照写。

type Entries = Record<string, string>

/** 给一组键加上前缀。 */
const scoped = (scope: string, entries: Entries): Entries =>
  Object.fromEntries(Object.entries(entries).map(([k, v]) => [`${scope}.${k}`, v]))

const proxy: Entries = {
  'server.label': 'Server',
  'server.hint': 'Domain or IP',
  'port.label': 'Port',
  'username.label': 'Username',
  'password.label': 'Password',
  'detour.label': 'Detour',
  'detour.hint': 'Proxy chain: connect through this outbound first, then to the server above',
}

const members: Entries = { 'members.label': 'Members' }

const dnsServer: Entries = {
  'server.label': 'Server',
  'server.hint': 'An IP is simplest; for a domain, choose the server that resolves it under "Advanced"',
  'port.label': 'Port',
  'detour.label': 'Via outbound',
  'detour.hint': 'Reach the DNS server through this outbound; leave empty to connect directly',
  'domain_resolver.label': 'Resolve the server address with',
  'domain_resolver.hint': 'Required when the server is a domain: the DNS server that resolves it',
}

const dnsTLS: Entries = {
  'server_name.label': 'TLS server name (SNI)',
  'server_name.hint': 'Leave empty to use the server address; certificates are always verified',
}

const percent = (name: string, description: string): Entries => ({
  name,
  description,
  'threshold.label': 'Threshold',
})

const daysAhead = (name: string, description: string): Entries => ({
  name,
  description,
  'threshold.label': 'Days ahead',
  'threshold.unit': 'days',
})

export default {
  'health.not_listening': 'sing-box is running but nothing listens on this port. Usually the certificate the inbound uses is not issued or cannot be read (the core then leaves the inbound out); see the logs.',
  'health.occupied_by_other': 'Another program holds this port, so sing-box could not listen. Find it with ss -lnp or lsof -i, then stop it or change the inbound port.',
  'health.unknown': 'Cannot tell whether sing-box listens on this port: the probe failed, or the panel may not inspect the sockets of the core.',
  'outbound.type.selector': 'Manual select',
  'outbound.type.urltest': 'Auto select (URL test)',
  'outbound.type.direct': 'Direct',
  ...scoped('outbound.socks', proxy),
  ...scoped('outbound.http', {
    ...proxy,
    'tls.label': 'TLS (HTTPS proxy)',
    'tls.hint': 'The certificate is always verified',
  }),
  ...scoped('outbound.shadowsocks', {
    ...proxy,
    'method.label': 'Encryption method',
    'password.hint': 'The 2022 methods take a base64 key',
  }),
  ...scoped('outbound.selector', {
    ...members,
    'default.label': 'Default',
    'default.hint': 'Leave empty for the first member',
  }),
  ...scoped('outbound.urltest', {
    ...members,
    'url.label': 'Test URL',
    'interval.label': 'Test interval (seconds)',
    'tolerance.label': 'Switch tolerance (ms)',
  }),
  ...scoped('outbound.wireguard', {
    'server.label': 'Peer address',
    'server.hint': 'Domain or IP of the WireGuard server (Endpoint in wg-quick)',
    'port.label': 'Peer port',
    'address.label': 'Local addresses',
    'address.hint': 'With prefix, e.g. 172.16.0.2/32, 2606:4700:110::2/128 (Address in wg-quick)',
    'private_key.label': 'Private key',
    'private_key.hint': 'base64 (PrivateKey in wg-quick); stored encrypted, can be replaced but never viewed',
    'peer_public_key.label': 'Peer public key',
    'peer_public_key.hint': 'base64 (PublicKey under [Peer])',
    'allowed_ips.label': 'Allowed IPs',
    'allowed_ips.hint': 'Defaults to 0.0.0.0/0, ::/0, i.e. all traffic',
    'reserved.hint': "Warp's client_id: three numbers from 0 to 255 (e.g. 12,34,56) or its base64",
  }),
  ...scoped('outbound.tor', {
    'detour.label': 'Detour',
    'detour.hint': 'tor connects through this outbound first, then into the Tor network (when your network blocks Tor)',
  }),
  ...scoped('outbound.direct', {
    'inet4_bind_address.label': 'IPv4 bind address',
    'inet4_bind_address.hint': 'An IPv4 address of this server, to pick the egress on multi-IP servers',
    'inet6_bind_address.label': 'IPv6 bind address',
    'inet6_bind_address.hint': 'An IPv6 address of this server',
    'bind_interface.label': 'Bind interface',
    'bind_interface.hint': 'e.g. eth0',
  }),

  'dns.type.https': 'DoH (HTTPS)',
  'dns.type.tls': 'DoT (TLS)',
  ...scoped('dns.https', { ...dnsServer, ...dnsTLS, 'path.label': 'Path' }),
  ...scoped('dns.tls', { ...dnsServer, ...dnsTLS }),
  ...scoped('dns.udp', dnsServer),
  ...scoped('dns.tcp', dnsServer),

  ...scoped('condition', {
    'domain_suffix.label': 'Domain suffix',
    'domain_suffix.hint': 'Includes all subdomains, e.g. google.com',
    'domain.label': 'Domain',
    'domain.hint': 'A full domain, e.g. example.com',
    'domain_keyword.label': 'Domain keyword',
    'domain_keyword.hint': 'A string contained in the domain, e.g. google',
    'geosite.label': 'Domain rule set (geosite)',
    'geosite.hint': 'A domain rule set from Loyalsoldier/clash-rules, e.g. google, gfw, reject, direct',
    'ip_cidr.label': 'Destination IP range',
    'ip_cidr.hint': 'e.g. 10.0.0.0/8; a single address works too',
    'geoip.label': 'IP rule set (geoip)',
    'geoip.hint': 'A name from Loyalsoldier/geoip, e.g. cn, private, telegram',
    'port.label': 'Destination port',
    'port.hint': 'A single port such as 443, or a range such as 1000-2000',
    'users.label': 'Users',
    'users.hint': 'Only match connections of these users (combined with other conditions by AND)',
    'source_ip_cidr.label': 'Source IP range',
    'source_ip_cidr.hint': "The client's IP, e.g. 203.0.113.0/24",
    'inbound.label': 'Inbounds',
    'inbound.hint': 'Only match connections coming in through these inbounds',
    'protocol.label': 'Protocol (sniffed)',
    'protocol.hint': 'The protocol sing-box sniffs from the connection content',
    'query_type.label': 'Query type',
    'query_type.hint': 'Only match queries of these types, e.g. AAAA (IPv6 address)',
  }),

  ...scoped('notify.kind', {
    ...scoped(
      'resource.cpu',
      percent('High CPU usage', 'Alerts after staying at or above the threshold for over a minute; recovers after staying 10 points below it for a minute'),
    ),
    ...scoped('resource.memory', percent('High memory usage', 'Same rule as CPU')),
    ...scoped('resource.disk', percent('Low disk space', 'Usage of the disk holding the data directory; same rule as CPU')),
    'core.crash.name': 'sing-box crashed',
    'core.crash.description':
      'The core exits unexpectedly and restarts, gives up after repeated crashes (turns failed), or cannot start when the panel starts',
    'inbound.unreachable.name': 'Inbound port unreachable',
    'inbound.unreachable.description':
      'sing-box is running, but an inbound port was not listened on by it in 3 checks in a row (about 1.5 minutes): not listening, or taken by another program. Reported again on recovery. Only this machine is checked; verify firewalls and cloud security groups from outside',
    'cert.renew_failed.name': 'Certificate issuance or renewal failed',
    'cert.renew_failed.description': 'Each failure reason is reported once (certmagic keeps retrying with backoff), and once more on recovery',
    ...scoped(
      'cert.expiring',
      daysAhead('Certificate expiring', 'Reminds once as the days left cross each threshold, and again at expiry; recalculated after renewal'),
    ),
    ...scoped(
      'user.expiring',
      daysAhead('User expiring', 'Same rule as certificate expiry; the suspension at expiry is reported by "User suspended"'),
    ),
    'user.suspended.name': 'User suspended',
    'user.suspended.description': 'Suspended automatically for using up the quota or expiring, and resumed automatically later (e.g. on the reset day)',
    'backup.failed.name': 'Scheduled backup failed',
    'backup.failed.description': 'Every failure is reported; the cooldown merges them',
  }),
  'notify.channel.telegram.help':
    'In Telegram, send /newbot to @BotFather to create a bot and get its Bot Token. Send the bot a message first (or add it to a group), then open https://api.telegram.org/bot<Token>/getUpdates: the chat id in the result is the Chat ID (negative for groups).',
  'notify.channel.telegram.chat_id.hint': '123456789, -100… (group) or @channel',

  'backup.target.local.name': 'Local directory',
  'backup.target.local.dir.label': 'Directory (absolute path)',
  'backup.target.s3.name': 'S3-compatible storage',
  'backup.target.s3.region.hint': 'us-east-1 (auto for Cloudflare R2)',
  'backup.target.s3.prefix.label': 'Path prefix',
  'backup.target.s3.addressing.label': 'Addressing style',
  'backup.target.webdav.url.label': 'Folder URL',
  'backup.target.webdav.username.label': 'Username',
  'backup.target.webdav.password.label': 'Password',

} satisfies Entries
