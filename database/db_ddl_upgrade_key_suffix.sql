-- ===========================================================================
-- ai-gateway-api 数据库增量升级脚本：api_keys 新增 key_suffix 列（尾 4 位检索）
--
-- 适用：已存在的 MySQL / SQLite 存量库升级到新版本（新装库直接执行 db_ddl.sql /
-- db_ddl_sqlite.sql 已包含该列，无需执行本脚本）。
--
-- 使用说明：
--   1. 升级前务必备份数据库。
--   2. 先执行本脚本完成加列加索引，再启动新版 ai-gateway-api。新版进程会在对外
--      提供 HTTP 服务前自动分批解密 api_key 并幂等回填 key_suffix。
--   3. 严禁用 UPDATE api_keys SET key_suffix = RIGHT(api_key, 4) 自行回填：
--      api_key 列存储的是密文（enc$v1$...），只有应用侧解密后的明文尾 4 才正确。
--   4. 本脚本非幂等：重复执行 ADD COLUMN 会报 "Duplicate column/key"，跳过即可。
--   5. 首次回填 UPDATE 会把被回填行的 updated_at 刷新一次（数据库自动时间戳/触发器
--      行为），created_at、api_key、api_key_hash 与业务配置不变。
--   6. 回滚到旧版本二进制时保留该列与索引不删即可正常兼容运行。
-- ===========================================================================

-- ---------------------------------------------------------------------------
-- MySQL 8+（在 mysql 客户端中直接执行以下语句）
-- ---------------------------------------------------------------------------
ALTER TABLE `api_keys`
  ADD COLUMN `key_suffix` varchar(4) NOT NULL DEFAULT '' COMMENT 'API-Key明文末尾4位（用于尾号精确检索）',
  ADD INDEX `idx_product_name_key_suffix` (`product_name`, `key_suffix`);

-- ---------------------------------------------------------------------------
-- SQLite（请勿在 mysql 客户端执行；使用 sqlite3 打开对应 .db 后单独执行下列语句）
-- ---------------------------------------------------------------------------
-- ALTER TABLE api_keys ADD COLUMN key_suffix TEXT NOT NULL DEFAULT '';
-- CREATE INDEX api_keys_product_name_key_suffix ON api_keys (product_name, key_suffix);
