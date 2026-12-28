# 接口变更说明：#341 API Key 列表服务端筛选/搜索/排序

## 1. 结论

> **本次代码交付范围说明**：按用户明确要求，本次只修改 `ai-gateway-api` 后端代码与文档，**未修改 `ai-gateway-web` 前端代码**。下列新增的 9 个 Query 参数在后端上线后即对任意 HTTP 调用方直接可用（全表生效）；但当前未改的前端仍开启 `client-filter`，控制台 UI 列内搜索仍只作用于当前页，需后续前端版本去掉 `client-filter` 并接入对应参数后才能在界面上体现全表效果（前端参考方案见 `design-changes.md` §6）。

- **无接口新增/删除，无 URI、HTTP Method、权限点变化**：仍为 `GET /open-api/v1/api-keys`（内部亦可通过既有 OpenAPI 前缀访问），鉴权 `iauth.FA(iauth.FeatureAPIKey, iauth.ActionReadAll)`。
- **纯增量 Query 参数**：新增 9 个可选参数（`id`、`key`、`key_suffix`、`description`、`quota_plan_unlimited`、`rate_limit_policy_enabled`、`entity_name`、`sort_by`、`sort_order`）；既有 `page`、`page_size`、`enabled`、`entity_id`、`unlimited_quota` 名称、类型、默认值、非法值 422 行为完全不变。不提供 issue 举例的 `keyword` 综合搜索参数，改由列级参数覆盖标识、描述、完整 Key、Key 尾 4 位检索目标（见 §7 说明）。
- **响应 JSON 不新增字段**：`key_suffix` 仅是存储/过滤辅助列，列表项结构不变（尾 4 位本就可从 `key` 明文字段推出，避免多余契约字段）。
- **数据库表结构增量变更（本期已纳入范围）**：`api_keys` 表新增非唯一列 `key_suffix varchar(4) NOT NULL DEFAULT ''` 及联合索引 `(product_name, key_suffix)`，提供增量升级 SQL 与服务启动时自动幂等回填，**不改已有列、不改 InnerAPI 导出结构**。详见 §8。
- **响应结构不变**：`Data` 仍为 `{ list: [...], pagination: { page, page_size, total } }`；`list` 元素字段、`quota_plan.balance` 实时余额、关联对象批量展开、空关联默认占位对象、只读角色 `key` 的 `xmask.Secret` 掩码规则全部保持 #337 后的现状。
- **`total` 口径扩展**：仍为「满足全部过滤条件的总条数（与分页无关）」，过滤条件从原有 3 个扩展为全部新老过滤参数的交集；内部由同一个 WHERE 构建函数同时供分页 `SELECT` 与 `COUNT(*)` 使用。
- **InnerAPI、导出与数据面无变更**：`/configs/mod-api-key` 等内部导出接口、`POST/PATCH/PUT/DELETE /api-keys*`、`GET /api-keys/{id}` 均不受影响。

## 2. `GET /open-api/v1/api-keys` Query 参数明细

### 2.1 参数总表

长度上限均沿用 `list.go:67` 既有 `len()`（字节数）校验口径，超限返回 **HTTP 422**，错误文案风格与 `entity_id` 一致。

| 参数名 | 类型 | 必填 | 默认值 | 参数含义与匹配规则 | 合法性条件（违反返回 422） |
|---|---|---|---|---|---|
| `page` | int | N | 1 | 页码 | 若传入必须 >0（`page must be > 0, got ...`） |
| `page_size` | int | N | 20 | 每页条数 | 若传入必须在 1~100（`page_size must be between 1 and 100, got ...`） |
| `enabled` | bool | N | 不过滤 | 按 `api_keys.enable` 精确过滤（Key 自身开关） | 布尔字符串（`true`/`false`，大小写按 `strconv.ParseBool` 支持范围） |
| `entity_id` | string | N | 不过滤 | 按挂载的 Entity ID **精确**过滤 | `len() <= 64`（`entity_id must be <= 64 characters, got ...`） |
| `unlimited_quota` | bool | N | 不过滤 | 按 **Key 级标志** `api_keys.unlimited_quota` 精确过滤（**不是** `quota_plan.unlimited`，见 §3） | 布尔字符串 |
| `id` | string（新增） | N | 不过滤 | 按 API-Key 标识（前端 `keyId` 列、issue 所称「AK 名」）**子串模糊**匹配 `id LIKE '%...%'` | `len() <= 255`，否则 422（`id must be <= 255 characters, got ...`） |
| `key` | string（新增） | N | 不过滤 | 按**完整 Key 明文精确匹配**（服务端计算 `api_key_hash` 走唯一索引 `uk_api_key_hash`；密文列不做子串 LIKE） | `len() <= 255`，否则 422（`key must be <= 255 characters, got ...`）；与 `key_suffix` 同时非空返回 422 |
| `key_suffix` | string（新增） | N | 不过滤 | 按 **Key 明文末尾 4 个字符精确等值匹配**（查询 `api_keys.key_suffix` 列及索引）；与页面掩码 Key 展示的尾 4 位一致。尾号可能重复，返回**所有匹配候选的分页列表**（`total` 可能 >1） | 非空时 `len()` 必须恰好 = 4 字节且不含空白字符（空格/制表/换行），否则 422（`key_suffix must be 4 non-whitespace characters, got ...`）；与 `key` 同时非空返回 422（`key and key_suffix are mutually exclusive`）；空串视为不过滤 |
| `description` | string（新增） | N | 不过滤 | 按描述 `description LIKE '%...%'` **子串模糊**匹配 | `len() <= 512`，否则 422（`description must be <= 512 characters, got ...`） |
| `quota_plan_unlimited` | bool（新增） | N | 不过滤 | 按**关联配额计划**的 `quota_plan.unlimited` 过滤（对应前端「配额类型」列）。`true`：已挂载且计划 `unlimited=1`；`false`：计划 `unlimited=0` **或未挂载配额计划**（与前端无计划时显示「有限」一致） | 布尔字符串（非法 bool 由 `BindForm` 返回 422） |
| `rate_limit_policy_enabled` | bool（新增） | N | 不过滤 | 按关联 `rate_limit_policy.enabled` 过滤（对应前端「限流状态」列）。`true`：已挂载且策略 `enabled=1`；`false`：策略 `enabled=0` **或未挂载限流策略**（与前端无策略时显示「未启用」一致） | 布尔字符串 |
| `entity_name` | string（新增） | N | 不过滤 | 按挂载 Entity 的名称 `entities.name LIKE '%...%'` 模糊过滤；未挂载 Entity 的行（`entity_id IS NULL`，页面显示 `-`）不匹配 | `len() <= 512`（`entities.name` 为 `VARCHAR(128)`，按 utf8mb4 最大 4 字节/字符预留），否则 422（`entity_name must be <= 512 characters, got ...`） |
| `sort_by` | string（新增） | N | 不过滤（默认 `inner_id ASC`） | 排序字段，白名单：`id`、`description`、`enabled`、`create_time`（分别映射 DB 列 `id`、`description`、`enable`、`created_at`） | 若传入非空必须在上表 4 个值之内，否则 422（`sort_by must be one of [id description enabled create_time], got ...`） |
| `sort_order` | string（新增） | N | `sort_by` 非空时默认 `asc` | 排序方向：`asc` 或 `desc`（大小写不敏感，服务端归一为小写） | 若传入非空必须是 `asc`/`desc`（忽略大小写），否则 422（`sort_order must be asc or desc, got ...`）；若 `sort_by` 为空而 `sort_order` 非空，返回 422（`sort_order requires sort_by`） |

### 2.2 组合与边界规则

1. **非空条件取 AND、`key` 与 `key_suffix` 互斥**：除 `key`/`key_suffix` 外，所有非空的新老筛选条件之间为 AND 关系。例如 `?id=ak-&description=生产` 等价于 `id LIKE '%ak-%' AND description LIKE '%生产%'`。`key` 与 `key_suffix` 同时传入非空时直接返回 422（不静默忽略其一）。接口不提供跨字段 OR 的 `keyword` 参数。
2. **空字符串忽略**：对 `id`、`key`、`key_suffix`、`description`、`entity_name` 传入空串 `""` 时视为未设置（不拼入 SQL），避免 `?id=` 这类空参数把结果过滤成空；服务端字符串参数不做自动 `TrimSpace`（Key 与描述可能含合法首尾字符；`key_suffix` 中的空白字符因校验规则直接 422，不会被悄悄 trim 成合法）。
3. **`LIKE` 通配符说明**：模糊匹配值由后端包成 `"%" + 输入值 + "%"` 并通过 `?` 参数绑定传给 MySQL/SQLite，无 SQL 注入风险；输入中的 `%` 和 `_` 按 SQL `LIKE` 通配符语义生效（`key` 与 `key_suffix` 均为 `=` 等值匹配，输入 `%` 也不具备通配含义，且 `key_suffix` 长度非 4 即 422）。
4. **Key 检索与加密/脱敏/尾号的关系**：
   - `key`（完整精确）：`api_keys.api_key` 存密文，`key` 参数在服务端通过 `xcrypto.KeyHash` 转为 HMAC-SHA256 后比对 `api_key_hash`，因此无论底层是否开启密钥加密都能命中；输入部分片段、前后缀或带 `*` 的掩码字符串不会命中（返回 `total=0, list=[]`）。
   - `key_suffix`（尾 4 精确）：直接对 `api_keys.key_suffix` 列做 `=` 等值查询，该列在创建/更新 Key 及启动回填时写入**明文 Key 的最后 4 个字节**（明文长度不足 4 时存全部明文，正常 Key 长度均远大于 4）。用户可直接输入页面掩码 Key 里看到的尾 4 位检索，**无需提供完整明文**。
   - 只读角色：两种参数都先按数据库条件过滤，返回时再由 `newResponse` 把 `key` 字段做 `xmask.Secret` 掩码（`前4 + ******** + 后4`），不泄露明文。只读用户看不到完整 Key，但有 `key_suffix` 后可直接按页面可见尾号搜索。
   - 尾号非唯一：`key_suffix` 可能匹配多行（返回列表，`total` 为匹配总数）；调用方不能假定 `total <= 1`。
5. **排序稳定性与分页顺序**：
   - 未传 `sort_by`：固定 `ORDER BY inner_id ASC`（`inner_id` 为表 `AUTO_INCREMENT` 主键）。
   - 传了合法 `sort_by`：生成 `ORDER BY <映射列> <ASC|DESC>, inner_id ASC`，保证相同排序值的行跨页不重复、不遗漏；排序作用于过滤后的全集再 `LIMIT/OFFSET`，因此排在前面/后面的数据可能来自任意页。
   - `OrderBy` 字符串完全由服务端固定列名白名单与校验后的方向拼接，绝不直接拼接外部 `sort_by` 原文。
6. **大小写敏感性**：`LIKE` 是否区分大小写沿用数据库表默认 collation（当前 `db_ddl.sql` 为 `DEFAULT CHARSET=utf8mb4`、未指定列级 collation，MySQL 默认大小写不敏感；SQLite 默认 `LIKE` 对 ASCII 不敏感、对非 ASCII 按二进制比较）。前端原先 `applyLocalFilter` 用 `toUpperCase()` 比较属前端本地行为，改为服务端筛选后统一以数据库 `LIKE` 语义为准，文档与联调说明中注明。

## 3. 易混淆参数对照：`unlimited_quota` vs `quota_plan_unlimited`

| 对比项 | 既有 `unlimited_quota`（保留不变） | 新增 `quota_plan_unlimited` |
|---|---|---|
| 过滤列/表 | `api_keys.unlimited_quota`（API Key 自身标志列） | `quota_plans.unlimited`（关联配额计划上的字段，经 `api_keys.quota_plan_id` 关联） |
| 对应前端展示 | 当前 `ApiKeyList.vue` 表格**没有**直接渲染这个列的列（前端 `quota_plan_unlimited` 列渲染的是 `quotaPlan.unlimited`，`fetchData` 中 `:578-580`） | 「配额类型」列（无限 / 有限） |
| `false` 额外包含 | `api_keys.unlimited_quota = 0` 的行 | `quota_plans.unlimited = 0` **或 `quota_plan_id IS NULL`** 的行（后者 UI 显示「有限」） |

两者同时传入时取 AND（交集）。

## 4. 受影响接口行为对照

| 场景 | 变更前（HEAD `ed59cc6`） | 变更后 |
|---|---|---|
| `GET /api-keys?page=1&page_size=20` | 默认第 1 页 20 条，`total` 为全部匹配数；无显式 `ORDER BY` | 返回内容结构、`total` 不变；显式按 `ORDER BY inner_id ASC` 稳定返回 |
| `GET /api-keys?id=proj&description=支付` | 无 `id`/`description` 参数，忽略之并返回未筛选第 1 页 | 全表筛选 `id` 含 `proj` 且 `description` 含 `支付` 的 key，跨页返回，`total` 为全表匹配数 |
| `GET /api-keys?key=<完整Key>` | 忽略 `key` | 精确命中该 Key 所在行（1 条，`total=1`）；输入不存在或片段 Key 时 `total=0, list=[]` |
| `GET /api-keys?key_suffix=3m7p` | 忽略 `key_suffix` | 返回所有尾 4 位等于 `3m7p` 的 Key（可能 0/1/多条），`total` 为匹配总数；只读角色同样可用 |
| `GET /api-keys?key_suffix=abc` 或 `?key_suffix=abcd%20` | 忽略 `key_suffix` | **422**（非 4 字节或含空白字符） |
| `GET /api-keys?key=ak-x&key_suffix=k3m7` | 忽略新参数 | **422** `key and key_suffix are mutually exclusive` |
| `GET /api-keys?quota_plan_unlimited=false` | 无此参数 | 返回关联计划 `unlimited=0` 或无配额计划的 key（与页面「有限」标签一致），`total` 同步过滤 |
| `GET /api-keys?sort_by=description&sort_order=desc` | 忽略排序参数 | 全表按 `description DESC, inner_id ASC` 排序后分页；前端翻页保持同一排序 |
| `GET /api-keys?sort_by=api_key` 或 `sort_by=id;DROP` 或 `sort_by=quota_plan_used` | 忽略 | **422**（白名单外字段一律拒绝，防注入/防密文排序） |
| `GET /api-keys?sort_order=desc`（无 `sort_by`） | 忽略 | **422** `sort_order requires sort_by` |
| 只读角色带筛选/排序访问 | 返回当页 20 条且 `key` 掩码 | 返回全表筛选/排序后的当前页，`key` 仍为 `xmask.Secret` 掩码 |
| `page=0`、`page_size=0/101`、`entity_id` 超长 | 422 | 不变 |

其他接口：

- `GET /api-keys/{id}`、`POST /api-keys`、`PATCH/PUT /api-keys/{id}`、`DELETE /api-keys/{id}`、`POST /api-keys/{id}/reset_quota`（如路由名以实际为准）：契约均不变。
- 内部其他调用 `FetchAPIKeyList` / `CountAPIKeyList` 的地方（如 Entity 删除前挂载检查只传 `EntityID`）：`APIKeyFilter` 新字段均为 nil，行为与 SQL 过滤完全不变（除 `FetchAPIKeyList` 内部默认补 `ORDER BY inner_id ASC`，对非分页调用方只是顺序更确定，不影响集合语义）。

## 5. 请求与响应示例

### 5.1 标识/描述模糊搜索 + 筛选 + 排序请求

```http
GET /open-api/v1/api-keys?id=proj-a&description=生产&enabled=true&quota_plan_unlimited=false&sort_by=create_time&sort_order=desc&page=1&page_size=20
```

完整 Key 精确查找请求：

```http
GET /open-api/v1/api-keys?key=ak-2v8x9k3m7p&page=1&page_size=20
```

按尾 4 位 `3m7p` 查找请求（与上面完整 Key 是同一把 `ak-2v8x9k3m7p` 的尾号）：

```http
GET /open-api/v1/api-keys?key_suffix=3m7p&page=1&page_size=20
```

### 5.2 200 成功响应示例（`Data` 内容）

外层由 `xreq` 包装为 `{ "ErrNum": 200, "ErrMsg": "success", "Data": ... }`，`Data` 示例：

```json
{
  "list": [
    {
      "id": "apikey-proj-a-01",
      "key": "ak-2v8x9k3m7p",
      "description": "proj-a 生产调用 Key",
      "enabled": true,
      "create_time": 1716883200,
      "update_time": 1716883200,
      "expired_time": -1,
      "unlimited_quota": false,
      "models": ["*"],
      "subnet": ["*"],
      "quota_plan": {
        "unlimited": false,
        "pass_when_no_enough_quota": false,
        "quota": 100000000,
        "unit": "total_token",
        "reset_period": "monthly",
        "balance": { "used": 50000000, "remaining": 50000000 }
      },
      "rate_limit_policy": { "enabled": false, "rules": null },
      "route_rules": { "enabled": false, "rules": [] },
      "entity_id": "ent-zhangsan-001",
      "entity": { "id": "ent-zhangsan-001", "name": "zhangsan", "type": "person" }
    }
  ],
  "pagination": { "page": 1, "page_size": 20, "total": 1 }
}
```

> 注：`total` 为满足 `id` + `description` + `enabled` + `quota_plan_unlimited=false` 四个条件交集的总条数，不是 `list.length`（上方 200 示例 JSON 展示的是示例数据形态，`total=1` 仅代表该示例集合命中 1 条）。`key` 字段在系统只读角色下为掩码串。

### 5.3 422 参数错误示例

`GET /open-api/v1/api-keys?sort_by=quota_plan_used`（非白名单字段）或 `?sort_by=id&sort_order=invalid`：

- HTTP 状态码：`422`；
- 响应体沿用 `xerror.WrapParamErrorWithMsg` 的 `xreq` 错误包装结构，`ErrMsg` 包含具体原因（如 `sort_by must be one of [id description enabled create_time], got quota_plan_used`）。

无匹配时的正常空结果：

```json
{
  "list": [],
  "pagination": { "page": 1, "page_size": 20, "total": 0 }
}
```

## 6. 文档同步点（后续实施 Step 3 执行）

| 文件 | 改动 |
|---|---|
| `design-docs/api-define/OpenAPI接口定义/api-keys.md` §2.2 | 输入参数（Query）表新增 §2.1 中 9 个参数（含类型、默认值、合法性条件与 422 说明，含 `key_suffix` 及与 `key` 互斥规则）；补过滤组合/空串忽略/Key 精确与尾号匹配及掩码说明/存量回填升级说明/`sort_by` 白名单与默认排序规则；`pagination.total` 描述更新为「满足全部过滤条件的总条数」 |
| `design-docs/api-define/OpenAPI接口定义/00-common.md` | 无需修改（分页默认值/范围与通用错误包装不变） |

## 7. 对应 Issue #341 建议逐条核对

| Issue 建议 | 本方案落实情况 |
|---|---|
| 后端 `GET /api-keys` 增加 `keyword`（匹配 key/name/description）等筛选参数，实现服务端筛选 | **服务端筛选目标采纳，`keyword` 参数形式不采纳（按评审结论调整）**：不新增跨字段 OR 的 `keyword`（当前前端无统一搜索框，各列搜索框独立输入与 AND 组合更贴合交互）；改用 7 个列级筛选参数覆盖标识/描述/Key/尾号检索——`id`（对应「AK 名 / Key 标识」，子串模糊）、`description`（描述子串模糊）、`key`（完整 Key 精确哈希匹配）、`key_suffix`（Key 末尾 4 位精确匹配，新增加列支持）、`quota_plan_unlimited`、`rate_limit_policy_enabled`、`entity_name` 关联列筛选 |
| 同时支持服务端排序（issue 标题与现象包含「排序只作用于当前页」） | **补充支持**：新增 `sort_by`/`sort_order`，本表白名单列 + `inner_id` 二级稳定排序；同时指出前端 `pageTable.vue` 当前根本不派发 `on-sort-change` 的缺陷并给出组件级修复 |
| `ApiKeyList` 去掉 `client-filter`，恢复 `@on-search-change` 走服务端分页 | **属前端配套改造，本次按用户要求未改 `ai-gateway-web` 代码**：后端已提供完整的全表筛选/排序接口支撑；`design-changes.md` §6 保留了后续前端改造（去 `client-filter`、接 `@on-search-change`/`@on-sort-change`、修 `pageTable` 排序事件与清空逻辑、`key` 列长度 4 分流）的完整参考方案，供前端版本单独实施 |
| 在接口支持服务端筛选前，至少在 UI 标明「仅筛选当前页」 | **本次不改前端 UI**：当前前端本来就处于 `client-filter` 当页筛选状态且未新增误导性文案，后端本次上线不改变现有前端行为；后续前端接入服务端筛选或临时提示由前端迭代自行处理 |

## 8. 数据库表结构变更、升级脚本与部署顺序（`key_suffix` 配套）

虽然 HTTP 响应 JSON 不新增字段，但 `key_suffix` 查询依赖 `api_keys` 表新增列，属于本期**数据库增量变更**（InnerAPI 导出结构与 BFE 数据面格式仍不变）。

| 项 | 变更内容 |
|---|---|
| MySQL 全量建库 `db_ddl.sql` | `api_keys` 表在 `api_key_hash` 后新增 `` `key_suffix` varchar(4) NOT NULL DEFAULT '' COMMENT 'API-Key明文末尾4位（用于尾号精确检索）' ``；新增普通联合索引 `INDEX idx_product_name_key_suffix (product_name, key_suffix)`（**非 UNIQUE**，允许多个 Key 同尾号） |
| SQLite 全量建库 `db_ddl_sqlite.sql` | `api_keys` 表新增 `key_suffix TEXT NOT NULL DEFAULT ''`；新增 `CREATE INDEX api_keys_product_name_key_suffix ON api_keys (product_name, key_suffix);` |
| 存量库升级脚本（新增文件） | 新建 `database/db_ddl_upgrade_key_suffix.sql`：包含 MySQL 的 `ALTER TABLE api_keys ADD COLUMN ... , ADD INDEX ...;` 与 SQLite 的 `ALTER TABLE api_keys ADD COLUMN ...` + `CREATE INDEX ...` 语句及说明（MySQL `ADD COLUMN` 非幂等，重复执行报 `Duplicate column` 跳过即可，风格对齐 `db_ddl_upgrade_to_0.0.11.sql`）。**禁止在脚本中用 `UPDATE api_keys SET key_suffix = RIGHT(api_key,4)` 回填**——`api_key` 列存的是密文，那样写进去的是密文尾 4。同步更新 `docs/zh_cn/upgrade.md` 说明升级步骤 |
| 存量回填方式 | 新二进制在启动阶段（`CheckEncryptedColumnTypes` 之后、`serverStartUp` 之前）**自动执行同步、分批、幂等回填**（解密 `api_key` 取明文尾 4 写入 `key_suffix`），在对外提供 HTTP 服务前完成，无人工脚本依赖；详见 `design-changes.md` §4.4。**注意**：回填 UPDATE 会使被回填老行的数据库 `updated_at`（对应响应中的 `update_time`）刷新为首次回填时间（MySQL `ON UPDATE` 与 SQLite `AFTER UPDATE` 触发器行为所致）；`create_time`、Key 密文/明文、配额、限流、Entity 挂载等业务数据均不变 |

**部署顺序（必须遵守）**：

1. 备份数据库，**先执行 `database/db_ddl_upgrade_key_suffix.sql`**（完成 `ALTER TABLE` 加列加索引）。
2. 再启动新版 `ai-gateway-api`：启动回填会先校验/查询 `key_suffix` 列，若漏做第 1 步（列不存在），进程会在启动时 **fail-fast 退出**并给出明确提示「先执行升级 SQL」，不会在运行期 `CreateAPIKey` 写入时才报 `Unknown column`。
3. 回填在服务监听端口前同步完成，因此新版本开始接客时，存量 Key 的 `key_suffix` 已就绪，不存在「新版本已上线但老 Key 搜不到尾号」的窗口（前提是升级脚本已执行）。

**回滚与旧二进制兼容**：

- 列保留不删的前提下，回滚到旧二进制安全：旧代码 `SELECT *` 经 `scanner.bind` 按 struct 字段绑定，自动忽略多出的 `key_suffix` 列；旧代码 `TAPIKeyParam` 不含该列，`INSERT` 走表默认值 `''`、`UPDATE` 不动该列。
- 因此回滚再重新升级到新版本也不会报错；若回滚期间旧二进制新建过 Key（其 `key_suffix` 为 `''`），再次启动新版本时会由启动回填自动补齐。
