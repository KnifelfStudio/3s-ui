// 中文是基准：英文（../en）的每个文件都 satisfies 对应的中文文件，缺键、多键都过不了类型检查。
import common from './common'
import errors from './errors'
import home from './home'
import inbounds from './inbounds'
import users from './users'
import certs from './certs'
import routing from './routing'
import settings from './settings'
import backup from './backup'
import logs from './logs'
import connections from './connections'
import diag from './diag'
import agent from './agent'
import account from './account'
import subscriptionRules from './subscriptionRules'
import subPage from './subPage'

export default {
  ...common,
  ...errors,
  ...home,
  ...inbounds,
  ...users,
  ...certs,
  ...routing,
  ...settings,
  ...backup,
  ...logs,
  ...connections,
  ...diag,
  ...agent,
  ...account,
  ...subscriptionRules,
  ...subPage,
}
