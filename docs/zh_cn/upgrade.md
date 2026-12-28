# 升级指南

本文档描述如何从一个已经部署的较早版本进行升级。

## API Key 尾号检索列 `key_suffix` 升级说明

本次变更为 `api_keys` 表新增一列 `key_suffix`（明文 Key 末尾 4 个字符，非唯一普通索引）以支持按尾 4 位检索 API Key（含只读角色按页面掩码尾号搜索）。接口响应 JSON 与 InnerAPI 配置导出格式均无变化。

**升级顺序（必须按此顺序执行）**：

1. 备份数据库。
2. 先执行增量加列加索引脚本（**不要直接用 `UPDATE ... RIGHT(api_key,4)` 回填**，因为 `api_key` 列存的是密文）：
   - MySQL：直接执行 `database/db_ddl_upgrade_key_suffix.sql` 中的 `ALTER TABLE` 语句（加列 + `idx_product_name_key_suffix` 联合索引）。
   - SQLite：用 `sqlite3` 打开数据库文件执行 `database/db_ddl_upgrade_key_suffix.sql` 末尾注释中的两条语句：
     ```sql
     ALTER TABLE api_keys ADD COLUMN key_suffix TEXT NOT NULL DEFAULT '';
     CREATE INDEX api_keys_product_name_key_suffix ON api_keys (product_name, key_suffix);
     ```
   - 全新安装的数据库直接执行新版 `db_ddl.sql` / `db_ddl_sqlite.sql` 即可，无需执行本脚本。
3. 部署并启动新版 `ai-gateway-api` 二进制，最后再升级 Dashboard（`ai-gateway-web`）。**顺序不可颠倒为「先启新二进制后加列」**：若未加列就启动新版进程，启动时的 `key_suffix` 回填预检会报错并拒绝启动（fail-fast），错误信息中会给出升级脚本路径提示。
4. 新版服务在对外监听端口前会自动完成存量 `key_suffix` 的同步、分批、幂等回填（解密 `api_key` 取明文尾 4 写回），无需手工回填脚本。因此新版本开始接客时，存量 Key 即可按尾号检索。
   - 回填可重复执行/崩溃后重启续跑；首次回填 UPDATE 会把被回填老行的 `update_time` 刷新一次（数据库自动时间戳/触发器机制），`create_time`、Key 值、配额与限流等业务配置不变。
   - 若采用滚动发布且灰度期间仍有旧版本实例新建了 API Key，这部分 Key 的 `key_suffix` 会在下次新实例启动时自动补齐（也可在全部实例切换完成后滚动重启一次新实例完成收尾）。
5. 回滚说明：回滚到旧版二进制时**保留 `key_suffix` 列与索引不删**即可正常兼容运行（旧代码读取会自动忽略多余列、写入走默认值）；旧版代码不支持 `key_suffix` 筛选参数。

## v0.0.11

### 升级路径

可以从如下版本升级至v0.0.11:

- v0.0.10

### 升级步骤

1. 获取 API Server 可执行程序，参考 [部署说明](./deploy.md)
2. 替换 ai-gateway-api 的可执行程序
3. mysql 数据库表结构更新

> 完整的 v0.0.10 → v0.0.11 增量升级脚本见 `database/db_ddl_upgrade_to_0.0.11.sql`（覆盖 EPP runtime、api_key_hash、k8s 实例池、批量任务、ai-cache/context/mirror/intent、operation-logs 过滤索引等全部 schema 变更；`api_key_hash` 回填等手动步骤见脚本末尾）。新装库请直接执行 `db_ddl.sql`。下面仅以 ai-cache 语义缓存二期为例给出存量加列语句。

> **启用 DB 落盘加密的部署必读（issue #264）**：`providers.api_keys` 在脚本 §1.6 中由 `JSON` 改为
> `MEDIUMTEXT`（列内存的是整列 `enc$v1$` 信封，不是合法 JSON，MySQL 严格模式会拒绝写入 →
> Provider 创建/修改 500、`scope=providers` 的收敛任务 failed）。该 `ALTER` 使用
> `ALGORITHM=COPY, LOCK=SHARED`，迁移期间阻塞写、允许读，请在发布窗口执行。
> **已在 2026-10-20 之前执行过本脚本的存量库**，只需补执行 §1.6 这一条语句（脚本非幂等，勿整体重跑）：
>
> ```
> ALTER TABLE `providers`
>   MODIFY COLUMN `api_keys` MEDIUMTEXT NULL COMMENT 'API key 列表（列加密整列信封，enc$v1$ 前缀；无前缀为明文 JSON 兼容）',
>   ALGORITHM=COPY, LOCK=SHARED;
> ```
>
> 新版本启动时会自检该列类型（仅当配置了 keyring）：若仍为 `JSON`，进程拒绝启动并在错误信息中给出上述语句，
> 而不是等到调用 Provider 接口时才 500。SQLite 部署无需任何操作（该列本就是 `TEXT`）。

```
ALTER TABLE ai_cache_rules ADD COLUMN `enable_semantic_cache` tinyint(1) NOT NULL DEFAULT 0 COMMENT '是否启用语义缓存: 0-否, 1-是（二期）';

CREATE TABLE IF NOT EXISTS `ai_cache_semantic_settings` (
  `id` BIGINT AUTO_INCREMENT PRIMARY KEY COMMENT '主键ID（恒为1语义，物理单行）',
  `top_k` INT NOT NULL DEFAULT 1 COMMENT '语义检索TopK（1-10）',
  `threshold` DOUBLE NOT NULL DEFAULT 0.15 COMMENT '相似度阈值（量纲与 threshold_relation 一致，0-2）',
  `threshold_relation` VARCHAR(8) NOT NULL DEFAULT 'lt' COMMENT '阈值比较: gt/gte/lt/lte',
  `created_at` DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP COMMENT '创建时间',
  `updated_at` DATETIME NOT NULL ON UPDATE CURRENT_TIMESTAMP COMMENT '更新时间'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='AI缓存语义全局设置表（单行）';
```

SQLite 部署对应语句（不支持 COMMENT/IF NOT EXISTS 以外的差异，ADD COLUMN 重复执行会报错，已执行过请跳过）：

```
ALTER TABLE ai_cache_rules ADD COLUMN enable_semantic_cache INTEGER NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS ai_cache_semantic_settings (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  top_k INTEGER NOT NULL DEFAULT 1,
  threshold REAL NOT NULL DEFAULT 0.15,
  threshold_relation TEXT NOT NULL DEFAULT 'lt',
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TRIGGER IF NOT EXISTS ai_cache_semantic_settings_updated_at AFTER UPDATE ON ai_cache_semantic_settings
  FOR EACH ROW BEGIN UPDATE ai_cache_semantic_settings SET updated_at = CURRENT_TIMESTAMP WHERE id = OLD.id; END;
```

## v0.0.2

### 升级路径

可以从如下版本升级至v0.0.2:

- v0.0.1

### 升级步骤

1. 获取 API Server 可执行程序，参考 [部署说明](./deploy.md) 
2. 替换 ai-gateway-api 的可执行程序
3. mysql 数据库表结构更新

```
ALTER TABLE users ADD COLUMN `type` tinyint(1) NOT NULL DEFAULT '0' AFTER name;
ALTER TABLE users ADD COLUMN `scopes` varchar(2048) NOT NULL DEFAULT '' AFTER `type`;

UPDATE users SET type = 0, scopes = 'System' WHERE roles = 'admin';
UPDATE users SET type = 1, scopes = 'Support' WHERE roles = 'inner';

ALTER TABLE users CHANGE COLUMN  `session_key`   `ticket` varchar(20) NOT NULL DEFAULT '';
ALTER TABLE users CHANGE COLUMN  `session_key_created_at`  `ticket_created_at` datetime NOT NULL DEFAULT '0000-01-01 00:00:00';

ALTER TABLE users DROP COLUMN `roles`;

ALTER TABLE users DROP INDEX  name_uni;
ALTER TABLE users ADD   UNIQUE KEY `name_uni` (`name`, `type`);
```

3. Dashboard 版本升级

请升级 Dashboard 到 v0.0.2 版本。

4. Conf-Agent 版本升级

需要 v0.0.1 或更新版本的 Conf-Agent 。

如果准备继续使用 v0.0.1 版本的 Conf-Agent , 请按如下方式编辑 `conf/conf-agent.toml`:

```
# old:
{"Authorization" = "Session {Token}"}

# now:
{"Authorization" = "Token {Token}"}
```