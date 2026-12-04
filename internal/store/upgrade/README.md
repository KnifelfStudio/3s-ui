# 数据库升级脚本

`N.sql` 把库从版本 N-1 升到 N（从 `2.sql` 起，连续编号）。库版本存在 SQLite 的 `PRAGMA user_version` 里，
面板启动时 `store.DB.Init` 发现库版本低于代码要求的版本，就在一个事务里按顺序执行缺的脚本，失败整体回滚。

改 `../schema.sql`（新库直接按它建）时必须同时加一份脚本，`TestUpgradeMatchesSchema` 会比对两条路径建出的结构。

脚本在事务里执行，不能写 `BEGIN`/`COMMIT`，也不能改 `PRAGMA foreign_keys`；重建带外键的表时用
`PRAGMA defer_foreign_keys = ON`。不要动 `user_version`，版本号由 `Init` 写。
