# Issue #341 变更摘要：「API Key 管理」列表搜索/筛选/排序改为服务端全量生效

> 对应上游 Issue：[rainway-ai-gateway/ai-gateway-api#341](https://github.com/rainway-ai-gateway/ai-gateway-api/issues/341)（【bug】「API Key 管理」列表的搜索/筛选/排序只作用于当前页，非全表数据）
>
> 状态：**后端代码与文档已按 `ai-gateway-api-rd-workflow` Phase 0~10 实施并验证通过**（未执行任何 `git commit`/`git push`；按用户要求**未修改 `ai-gateway-web` 代码**）。本文基于 `ai-gateway-api` HEAD `ed59cc6`（含已实施的 #337 优化）与 `ai-gateway-web` HEAD `6e5585b` 源码核对编写，实施记录见 §8.0 Phase 清单及 `design-changes.md` §10。
>
> 配套文档：[api-changes.md](./api-changes.md)、[design-changes.md](./design-changes.md)

## 1. 问题来源与现象

Issue #341 报告：

1. 打开控制台「API Key 管理」，在列表某列搜索框输入关键字，只匹配当前已加载的 20 条数据；换页后结果不同，其他页的 API Key 搜不到。
2. Issue 分析根因：
   - 前端提交 `7dc6927` 给 `pageTable` 加了 `clientFilter`：`serverPagination && clientFilter` 时，`searchTable` 不再派发 `on-search-change`，改走 `applyLocalFilter()` 只过滤当前页 `tableData`；`ApiKeyList.vue` 开启了 `client-filter`。
   - 后端 `APIKeyListReq`（`endpoints/openapi_v1/api_key/list.go:40-46`）只有 `page`、`page_size`、`enabled`、`entity_id`、`unlimited_quota`，缺少关键字/描述/Key 等筛选参数，前端想全表搜也没有接口可用。
   - 前端提交 `51778a6` 已为 `ApiKeyList` 接入真分页（`server-pagination`、`page_size=20`），与 `clientFilter` 叠加形成「服务端分页 + 当前页内本地筛选」。
3. Issue 建议：后端 `GET /api-keys` 增加 `keyword`（匹配 key/name/description）等筛选参数并实现服务端筛选；前端 `ApiKeyList` 去掉 `client-filter`、恢复 `@on-search-change` 走服务端分页；过渡期至少在 UI 标明「仅筛选当前页」。

## 2. 当前代码核对（源码直读结论）

### 2.1 后端 `ai-gateway-api`（HEAD `ed59cc6`）

| 项 | 核实结果 |
|---|---|
| 请求参数结构 | `endpoints/openapi_v1/api_key/list.go:40-46` 仅有 `Page`/`PageSize`/`Enabled`/`EntityID`/`UnlimitedQuota`，确实无关键字、描述、Key、关联状态筛选和排序参数。 |
| 分页与 `total` | 自 #303 起 `list.go:63-82` 强制校验分页并 `ResolvePagination`（默认 `page=1, page_size=20`），非法分页 422。自 #337 起 `total` 走 `APIKeyManager.CountAPIKeyList` → `dao.TAPIKeyCount`（`SELECT count(*)`），列表关联对象走 `populateAssociatedDataBatch` 批量 `IN` 查询，`newResponse` 只做只读掩码。本次改造**直接复用这套常数级查询骨架**，不回退到全量物化。 |
| `APIKeyFilter` 与过滤转换 | `model/api_key/api_key.go:83-97` 的 `APIKeyFilter` 含 `ID`（精确等值）、`Key`（精确哈希等值）、`Enabled`、`EntityID`、`UnlimitedQuota` 等。`storage/rdb/api_key/api_key.go:99-126` 的 `newAPIKeyFilterToParam` 把 `filter.Key` 转为 `api_key_hash = xcrypto.KeyHash(key)`（HMAC-SHA256 精确匹配）。注意：`filter.ID` 被更新/删除等路径复用为**精确等值**，列表模糊搜不能直接把模糊串塞进 `ID`，需新增独立 `IDLike` 等字段。 |
| Key 存储形态（关键约束） | `api_keys.api_key` 列存的是**密文**（`enc$v1$...` 前缀，历史数据可能为明文，`db_ddl.sql:302` 注释与 `api_key.go:189` `DecryptIfEnabled`），`api_key_hash` 是稳定 `HMAC-SHA256(明文)`（`lib/xcrypto/keyring.go:43-47`）。因此 SQL 层**无法对 `api_key` 做明文子串 `LIKE`**（密文 LIKE 无意义），只能按完整 Key 算 `api_key_hash` 做精确匹配；`api_key_hash` 上有唯一索引 `uk_api_key_hash`。当前表中**没有尾号列**，全 Key HMAC 也无法按尾 4 反查，因此本期评审确认新增明文尾号列 `key_suffix`（见 §4 决策）。 |
| API Key 的「名字」 | `api_keys` 表没有独立 `name` 列。前端第一列 `key: 'id'`（`apiKey.keyId`）即用户口中的「AK 名 / 标识」（列 `db_ddl.sql:301` `id varchar(255)`，`uk_id` 唯一索引）；描述为 `description varchar(512)`；`product_name` 固定为内部常量 `"AI_product"`（`create.go:34`），且 `APIKeyParam.ProductName` 的 JSON tag 为 `json:"-"` 不对外暴露。因此检索「AK 名」应对应筛选 `id` 列。 |
| DAO 查询构建限制（关键坑） | `storage/rdb/internal/dao/internal/curd.go:40` 的 `queryList` 调 `Struct2Where(where)`，而 `builder.go:63-65` 的 `struct2map` 对非 struct 类型（如 `map[string]interface{}`）**直接返回 `nil`**——若把 map 传给现有 `TAPIKeyList`/`QueryList` 会**静默丢掉全部 WHERE 条件变成全表查询**。gendry 原生支持 `"field like"`、`"_or": []map[string]interface{}`、`builder.IsNull`，且 `Like.Build()`（`gendry/builder/dao.go:87-102`）**不会自动补 `%`**，值需自行包 `%...%`（参数化 `?` 传入，无 SQL 注入）。 |
| 排序参数惯例与注入风险 | 仓库已有 `sort_by` / `sort_order` 命名先例（`endpoints/openapi_v1/security/list.go:45-46`、`model/shared/types.go:246-247`）。`security` 层对 `SortBy` 做了白名单收敛（`keyrotate.go:215`），但 `storage/rdb/route_rules/route_rules.go:242-249` 把 `*filter.SortBy` 原样拼进 `OrderBy` 字符串，存在注入隐患，本方案**不照搬该写法**，必须走固定白名单列名映射。 |

### 2.2 前端 `ai-gateway-web`（HEAD `6e5585b`）

`src/modules/APIKey/components/ApiKeyList.vue` 开启 `server-pagination="true"` 与 `client-filter`（`:31-33`），`fetchData()`（`:545-567`）只传 `{ page, page_size }`。各列能力及数据来源如下：

| 列 key | 展示字段来源 | 当前配置 | 能否直接 SQL 筛选 / 排序 |
|---|---|---|---|
| `id` | `row.id` | `searchable: true`, `sortable: 'custom'` | 能：`api_keys.id LIKE`；排序列 `id` |
| `key` | `row.key`（明文经 `first8****last4` 截断展示；只读角色后端已 `xmask.Secret` 掩码） | `searchable: true`, `sortable: 'custom'` | 支持两种精确筛选：完整 Key（`api_key_hash`）或**末尾 4 位**（新增 `key_suffix` 列）；不支持子串；**排序无意义**（DB 列是密文） |
| `description` | `row.description` | `searchable: true`, `sortable: 'custom'` | 能：`description LIKE`；排序列 `description` |
| `enabled` | `row.enabled`（select：`'true'`/`'false'`） | `searchable: true`, `sortable: 'custom'` | 能：`enable = ?`；排序列 `enable` |
| `quota_plan_unlimited` | `row.quota_plan.unlimited === true`（注意是**配额计划**的 `unlimited`，不是 `api_keys.unlimited_quota`） | `searchable: true`, `sortable: 'custom'`, select | 筛选能：关联 `quota_plans.unlimited` 预查；排序为关联表字段，需 JOIN 不支持（见决策） |
| `quota_plan_used` | `row.quota_plan.balance.used`（来自 Redis MGET 实时余额换算，不在 MySQL 表中） | `searchable: true`, `sortable: 'custom'` | **SQL 无法直接全局筛选/排序**（需全量拉行 + 读 Redis 后内存处理，破坏分页与性能目标） |
| `rate_limit_policy_enabled` | `row.rate_limit_policy.enabled`（select：`'true'`/`'false'`） | `searchable: true`, `sortable: 'custom'`, select | 筛选能：关联 `rate_limit_policies.enabled` 预查（`false` 须含无策略 key）；排序为关联字段 |
| `entity_name` | `row.entity.name` | `searchable: true`, `sortable: 'custom'` | 筛选能：关联 `entities.name` 预查 `entity_id`；排序为关联字段 |

**`pageTable.vue` 额外核出的 3 个前端组件缺陷（只删 `client-filter` 不会自动修好）**：

1. **服务端模式下排序根本不会通知父组件**：`pageTable.vue:575-626` 的 `sortChange(data)` 没有 `$emit('on-sort-change', ...)`（全文件 `$emit` 仅 `on-search-change`、`on-page-change`、`dragDrop`、`on-row-click` 5 处）。即使去掉 `client-filter`，点击排序仍只对当前页 `showTableData` 做本地排序（`:604-625`），`ModelPrices`/`OperationLogs` 里写的 `@on-sort-change` 实际收不到事件（它们的 `onSortChange` 也是 `TODO` 空实现）。
2. **搜索触发时组件不自行重置页码**：`searchTable`（`:405-413`）在 `serverPagination && !clientFilter` 下直接派发 `on-search-change` 后 return，不改 `page.currentPage`。需由父组件在 `onSearchChange` 中设 `this.page = 1`，利用已有 `currentPage` watcher（`:320-325`）同步回表格页码并重新请求。
3. **`clearSearchConditions()` 不派发搜索事件**：`:418-427` 只清本地 `searchMessage` 并调 `applyLocalFilter()`。而 `ApiKeyList.vue` 的新增/编辑/删除成功回调都会先调 `resetTableSearch()`（其内部调 `clearSearchConditions()`）再调 `this.fetchData()`。去掉 `client-filter` 后若不修这里，父组件 `searchParams` 残留旧条件，后续翻页会把已「清空」的旧筛选条件重新带上，且首次刷新会请求两次。

## 3. 目标与验收口径

1. **全表筛选**：`GET /open-api/v1/api-keys` 支持列级筛选 `id`（标识子串模糊）、`key`（完整 Key 精确哈希）、`key_suffix`（Key 末尾 4 位字符精确匹配，支持普通与只读角色按页面可见尾号检索，返回可能多条同尾候选列表）、`description`（描述子串模糊）、`enabled`、`quota_plan_unlimited`、`rate_limit_policy_enabled`、`entity_name`（Entity 名称子串模糊），并保留原有 `page`/`page_size`/`entity_id`/`unlimited_quota`。除 `key`/`key_suffix` 互斥外，所有非空筛选条件之间按 AND 组合，`total` 与 `list` 使用完全相同的 WHERE 条件，`total` 为全表过滤后总数而非当页条数。
2. **服务端排序**：支持 `sort_by` / `sort_order`，白名单限定本表可排序列，追加 `inner_id` 二级排序键保证同值跨页不重复、不遗漏；未指定排序时默认 `ORDER BY inner_id ASC`，消除原先无 `ORDER BY` 分页的潜在顺序漂移。
3. **本次代码交付边界（按用户明确要求调整）**：本次**只修改 `ai-gateway-api` 代码，不修改 `ai-gateway-web` 代码**。后端 `GET /api-keys` 具备完整的服务端全表筛选/排序能力，任意 HTTP/API 调用方传参即可直接跨页检索。当前 `ai-gateway-web` 前端未改动（仍开启 `client-filter`），控制台 UI 列内搜索仍只过滤当前页；前端去掉 `client-filter` 并接入新参数属后续前端迭代配合事项（参考方案保留在 `design-changes.md` §6，便于后续单独立项实施）。
4. **性能不回退（延续 #337）**：列表 SQL 条数保持常数级，不全量解密非当前页行、不逐 key 单查关联、不逐 key GET Redis；无筛选预查时仍是最多 6 条 SQL + 按 `unit` 分组的 MGET。带关联筛选预查时最多增加 3 条窄 ID 列查询（不 `SELECT *` 拉大对象）。
5. **安全与兼容**：全部条件参数化绑定，`sort_by`/`sort_order`/`key_suffix` 严格校验（非法返回 422）；只读角色返回的 `key` 仍按 `xmask.Secret` 掩码；**数据库仅对 `api_keys` 增量新增一列 `key_suffix` 和一个普通联合索引（非 UNIQUE）**，不改已有列、不改配置导出、不影响 InnerAPI 与 BFE 数据面；存量数据在新进程对外服务前自动完成幂等回填。

## 4. 关键决策（选型结论）

| 决策点 | 结论 | 理由 |
|---|---|---|
| 是否提供 issue 举例的 `keyword` 参数 | **不提供 `keyword`**，改由 `id`（标识模糊）、`description`（描述模糊）、`key`（完整 Key 精确哈希）三个列级参数覆盖 issue 要求的 key/name/description 检索目标 | 当前前端 `pageTable` 是各列独立搜索框（列间条件本就是 AND 组合），没有跨列统一搜索框；额外提供跨字段 OR 的 `keyword` 会与 `id`/`description`/`key` 功能重叠、增加接口与维护成本。`api_keys` 无 `name` 列，issue 的「name」即 `id`；`api_key` 密文不能子串搜，完整 Key 通过 HMAC 哈希走 `uk_api_key_hash` 精确命中 |
| Key 列完整搜索 | `key` 参数做**完整 Key 精确匹配**（复用 `APIKeyFilter.Key` → `KeyHash` 机制） | 密文列不支持子串 LIKE，但完整 Key 走 `api_key_hash` 唯一索引精确查询零额外成本。 |
| Key 尾号搜索（评审新增，选项 A） | 新增 **`key_suffix`** 参数（严格 4 字节且不含空白字符，否则 422；与 `key` 非空互斥 422）+ `api_keys.key_suffix varchar(4) NOT NULL DEFAULT ''` 明文列 + `(product_name, key_suffix)` 普通联合索引，查询用 `key_suffix = ?` 等值匹配 | **需求合理**：两种角色页面掩码 Key 都保留尾 4（只读角色 `xmask.Secret` 无完整明文，尾号是其唯一能拿到的 Key 片段），且符合业界密钥按尾号检索习惯。明文尾 4 与页面展示一致、不扩大泄露面，比尾 4 HMAC 列简单直观；等值索引查询与 `LIMIT`/`COUNT(*)` 完美兼容、零额外 SQL。否决密文 `RIGHT`（密文尾与明文无关）和全量解密内存截尾（破坏 #337 常数查询目标） |
| 尾号非唯一语义 | `key_suffix` 查询定位为「**筛出少量同尾候选列表**」，不承诺唯一；前端 `key` 列搜索框输入**恰好 4 个字符**时自动作为 `key_suffix` 发送，否则作为 `key` 完整精确发送，placeholder/提示写明「输入末尾 4 位或完整 Key」 | 4 位字符组合空间有限（几千 Key 撞尾常见），前端按输入长度 4 自动分流简单可预测；调用方 API 也可显式选用 `key` 或 `key_suffix` |
| 存量 `key_suffix` 回填与升级顺序 | 提供 `database/db_ddl_upgrade_key_suffix.sql`（MySQL/SQLite 增量加列加索引）+ **服务启动阶段自动分批幂等回填**（`main.go` 在 `CheckEncryptedColumnTypes` 之后、`serverStartUp` 监听之前调用 `BackfillAPIKeySuffix`）；列不存在时报错 fail-fast 拒绝启动并提示先执行升级 SQL | 启动前同步完成 → 新进程一旦接客就不存在「存量老 Key 尾号为空搜不到」的窗口；不依赖人工跑 Python/SQL 脚本；幂等可断点续跑；严禁用 SQL `RIGHT(api_key,4)` 回填密文 |
| 模糊搜字段命名 | HTTP 参数用 `id`（子串模糊）、`description`（子串模糊）、`entity_name`（子串模糊）；Go `APIKeyFilter` 对应新增 `IDLike`、`DescriptionLike`、`EntityNameLike` | HTTP 查询参数 `?id=` 子串模糊符合列表筛选直觉；Go filter 不占用 `ID`（精确等值，写路径依赖），避免语义串扰。 |
| `quota_plan_unlimited` vs 既有 `unlimited_quota` | **新增 `quota_plan_unlimited` 参数**过滤关联 `quota_plans.unlimited`，既有 `unlimited_quota`（`api_keys` 表 key 级标志）保持不变 | 前端「配额类型」列渲染的是 `quota_plan.unlimited`，若把列筛选直接塞给既有 `unlimited_quota` 会过滤错对象（例如 key 级 `unlimited_quota` 为 true 会覆盖 quota_plan 展示吗——`ApiKeyList.vue:280` 只看 `quota_plan.unlimited`），必须按列实际语义映射。 |
| 关联布尔筛选 `false` 口径 | `quota_plan_unlimited=false` 包含 `quota_plan_id IS NULL` 或关联 plan `unlimited=0` 的行；`rate_limit_policy_enabled=false` 包含 `rate_limit_policy_id IS NULL` 或关联策略 `enabled=0` 的行 | 前端 `render` 对无关联记录（默认空对象）也显示「有限」/「未启用」（`ApiKeyList.vue:281`、`:308`），若 SQL 只查 `IN (ids)` 会把未挂载/无策略的 key 漏掉，造成筛选结果与页面显示值不一致。实现上用 `COALESCE(col,0) IN (0, ...ids)` 单条件表达（`id` 自增主键从 1 开始，0 永不与真实 ID 冲突），避免引入 `_or` 条件组与空 `IN` 报错（两个 `false` 关联筛选同时传时也无需叠加多个 `_or`）。 |
| 关联筛选空结果集 | 预查返回空 ID 集合时：`true`/`entity_name` 直接 `matchNone`（列表返回空 `list`、`total=0`，不再发主查询）；`false` 因 `COALESCE` 列表含哨兵 `0` 自然退化为 `col IS NULL`，无需特判空 `IN` | gendry 对非 nil 空切片 `in` 会报 `errEmptySliceCondition`，且 `struct2map` 不会跳过非 nil 空切片；统一收口处理杜绝误返回全表。 |
| 服务端排序范围 | 白名单仅开放 `api_keys` 本表列：`id`、`description`、`enabled`（`enable` 列）、`create_time`（`created_at` 列，供 API 调用方使用）；未传 `sort_by` 默认 `ORDER BY inner_id ASC`，指定排序时追加 `, inner_id ASC` | 当前 DAO 基于 gendry `BuildSelect` 单表查询，关联列排序需引入 JOIN/子查询排序，改动大且跨 MySQL/SQLite 收益低；`key` 是密文列排序无意义，`quota_plan_used` 在 Redis。前端列 `sortable` 严格与后端白名单对齐（只保留 `id`、`description`、`enabled` 的 `sortable: 'custom'`）。 |
| `quota_plan_used` 列筛选/排序 | 前端关闭该列 `searchable` 与 `sortable` | 已用量由 Redis 余额动态计算（`quota - remaining`），非数据库列；全局内存筛选/排序需拉全量行+全量 MGET，违背 #337 已解决的性能目标。展示不受影响。 |
| `pageTable.vue` 排序事件 | 在 `sortChange` 开头（更新 `activeSortKey` 后）加分支：`serverPagination && !clientFilter` 时派发 `$emit('on-sort-change', { key: data.key, order: data.order })` 并 `return`（含 `order === 'normal'` 情况） | 最小侵入修复组件缺陷；不影响 `clientFilter=true` 的旧页面，也不影响非服务端分页页面（`Security` 等页面后续也能受益，其已写好的 `onSortChange` 签名正是 `{key, order}`）。 |

## 5. 影响范围与文件清单（实施时）

### 5.1 后端 `ai-gateway-api`（本次代码变更范围）

| 层级 | 文件 | 改动概述 |
|---|---|---|
| OpenAPI | `endpoints/openapi_v1/api_key/list.go` | `APIKeyListReq` 新增 `id`/`key`/`key_suffix`/`description`/`quota_plan_unlimited`/`rate_limit_policy_enabled`/`entity_name`/`sort_by`/`sort_order`；补充字符串长度、`key_suffix` 4 字节非空白与 `key` 互斥、`sort_by`/`sort_order` 白名单校验（422）；映射进 `APIKeyFilter` |
| Model | `model/api_key/api_key.go` | `APIKeyFilter` 新增 `IDLike`、`DescriptionLike`、`KeySuffix`、`QuotaPlanUnlimited`、`RateLimitPolicyEnabled`、`EntityNameLike`、`SortBy`、`SortOrder` 字段；`APIKeyParam` 不加 `KeySuffix`（响应 JSON 不变）；`APIKeyManager` 与 `APIKeyStorager` 接口签名均**不变** |
| Storage | `storage/rdb/api_key/api_key.go`、新增 `storage/rdb/api_key/suffix_backfill.go` | `api_key.go` 中新增包级 `buildAPIKeyListWhere`（将 filter 转为 `dao.TAPIKeyParam`/`dao.TAPIKeyListExtraCond` 后调用 `dao.TAPIKeyBuildListWhere`）；`FetchAPIKeyList` 改用 `dao.TAPIKeyListByMap`、`CountAPIKeyList` 复用同一 WHERE map 调 `dao.TAPIKeyCountByMap`；`newAPIKeyDataToParam` 在明文 `Key` 非空分支同步写 `KeySuffix`；`newAPIKeyFilterToParam` 增加 `KeySuffix` 精确映射。`suffix_backfill.go` 中放 `BackfillAPIKeySuffix` 与 `keyLast4`（详见 design-changes §4.4） |
| 启动入口 | `main.go` | 在 `rdb.Init()`、`CheckSecretAtRest()`、`CheckEncryptedColumnTypes()` 之后、`serverStartUp()` 之前调用 `api_key.BackfillAPIKeySuffix(context.Background(), stateful.NewBFEDBContext, 200)`，失败 `stateful.Exit` fail-fast |
| DAO 通用 | `storage/rdb/internal/dao/internal/curd.go` | 抽取/新增 `QueryListMap(dbCtx, table, whereMap, fields, rst)`，直接接收已构造好的 `map[string]interface{}` 与可选 `fields` 投影列（绕开 `Struct2Where` 不支持 map 的问题），内部复用原有 `SQLRecord` 计时/日志与 `scanner.Scan` 逻辑 |
| DAO | `storage/rdb/internal/dao/table_api_keys.go`、新增 `table_api_keys_where.go` | `TAPIKey`/`TAPIKeyParam` 增加 `KeySuffix`；保留既有 `TAPIKeyList` / `TAPIKeyCount` 签名不动（后者改调私有 `tAPIKeyCountWhereMap`）；新增 `TAPIKeyListByMap` / `TAPIKeyCountByMap`（强制剥离 `_limit`/`_orderby`）/ `TAPIKeyListPendingKeySuffix`；`table_api_keys_where.go` 实现 `TAPIKeyBuildListWhere` 统一拼装 WHERE 与关联预查（置于 `dao` 包是因 Go `internal` 可见性规则限制 `dao/internal` 只能被 `dao` 子包导入） |
| DAO 预查 | `storage/rdb/internal/dao/table_quota_plans.go`、`table_rate_limit_policies.go`、`table_entities.go` | 各加 1 个只 SELECT 主键/业务 ID 列的窄查询函数（按 `unlimited` / `enabled` / `name like`），避免扫描整行大 JSON/TEXT 字段 |
| 数据库 DDL / 升级脚本 / 文档 | `db_ddl.sql`、`db_ddl_sqlite.sql`、新增 `database/db_ddl_upgrade_key_suffix.sql`、`docs/zh_cn/upgrade.md` | 全量建库 DDL 加 `key_suffix` 列与普通联合索引；新增 MySQL/SQLite 增量升级脚本（严禁 SQL 直接 `RIGHT(api_key,4)` 回填密文）；`upgrade.md` 写明「先跑升级 SQL → 再启动新版本自动回填 → 启动完成即全量可搜」 |

### 5.2 前端 `ai-gateway-web` 后续参考（**本次不修改前端代码**，供后续前端迭代参考）

> 按用户明确要求，本次 `ai-gateway-web` 仓库未做任何文件改动（`git status` 干净）。下表仅为后续前端单独改造时的参考要点；在对应前端版本上线前，控制台 UI 列搜索仍是 `client-filter` 当前页行为，后端接口本身不受此限制。

| 文件 | 改动概述 |
|---|---|
| `src/components/table/pageTable.vue` | ① `sortChange` 增加 `serverPagination && !clientFilter` 分支：派发 `on-sort-change`（`{key, order}`）后 return，不走本地排序；② `clearSearchConditions` 在该模式下清理搜索条件与 `activeSortKey`/`activeSortOrder` 跟踪值并 emit 一次 `on-search-change({})`（不 emit `on-sort-change`）。 |
| `src/modules/APIKey/components/ApiKeyList.vue` | 去掉模板 `client-filter`，增加 `@on-search-change="onSearchChange"`、`@on-sort-change="onSortChange"`；`key`、`quota_plan_unlimited`、`quota_plan_used`、`rate_limit_policy_enabled`、`entity_name` 去掉 `sortable`，`quota_plan_used` 同时去掉 `searchable`；`buildListParams` 中将 `key` 列输入值**长度恰为 4 时映射为 `key_suffix`、否则映射为 `key`**（并提示「输入末尾 4 位或完整 Key」）；新增 `searchParams`/`sortBy`/`sortOrder` 状态并在 `fetchData` 中拼入请求参数；新增 `onSearchChange`（重置 `page=1`）与 `onSortChange`（映射 `normal` 清除排序、重置 `page=1`）；收敛 `resetTableSearch` 与增删改回调避免双请求。 |

### 5.3 需要同步调整的既有测试内嵌 DDL 与不改动的部分

- **测试内嵌 DDL**：`storage/rdb/api_key/api_key_test.go:44` 内嵌了 `CREATE TABLE api_keys (...)`，需同步加上 `key_suffix` 列定义（`test/integration` 的 SQLite 建库直接读 `db_ddl_sqlite.sql`，自动继承新列）。
- **已有表列与索引不变**：`uk_id`、`idx_product_name`、`uk_api_key_hash` 及外键索引均保留不动，只新增 `key_suffix` 列和 `(product_name, key_suffix)` 普通索引。
- `APIKeyStorager` 接口与 `APIKeyManager` 方法签名 → 8 处实现该接口的测试 fake **不需要补方法、不会编译失败**。
- InnerAPI `/configs/mod-api-key` 等导出链路、BFE 数据面、`conf-agent` 均不涉及。

## 6. 性能与 SQL 预算

设 `P = page_size ≤ 100`，`U = 配额单位种类数`（通常 1~2）：

- **无新增筛选/排序时**：与 #337 现状完全一致——1 条分页 `SELECT` + 最多 4 条关联 `IN` + 1 条 `COUNT(*)`（最多 6 条 SQL）+ `U` 次 MGET；默认 `ORDER BY inner_id ASC` 沿主键顺序扫描 `product_name` 索引，无额外 filesort 成本。
- **带本表模糊筛选或 `key`/`key_suffix` 时**：仍是最多 6 条 SQL（WHERE 条件合并进列表 `SELECT` 与 `COUNT(*)`，各只算一次）；`key_suffix` 走 `(product_name, key_suffix)` 联合索引 `=` 等值查询、无预查，`key` 走 `uk_api_key_hash` 唯一索引；模糊 `LIKE` 在 `idx_product_name` 缩小后的集合内过滤，不整表解密非当前页行。
- **带关联列筛选时**：每启用 1 类关联筛选，分页列表与 `COUNT(*)` 各自需要相同过滤条件而**各执行 1 条**仅查 ID 列的窄预查 SQL（每类每 HTTP 请求共 **2 条**，最多 3 类即 6 条预查），故单次列表请求最多 `6 + 2×3 = 12` 条 SQL（严格常数级，与页大小无关）。关联表小、只取 ID 列，预查结果不做跨请求缓存以保证一致性与简单性（集成测试实测 5 次请求预查增量为精确 10 条，`page_size=1` 与 `20` 完全一致）。
- 明确不做：为搜索 Key 子串而解密全表、为 `quota_plan_used` 排序而全量拉 Redis、为关联列排序引入多表 JOIN。

## 7. 兼容性与风险

### 7.1 兼容性

- **纯增量 API 变更**：不新增/删除路由，URI、Method、权限点（`FeatureAPIKey + ActionReadAll`）不变；既有 5 个 Query 参数名称、类型、默认值、422 校验行为完全不变。老调用方不传新参数时返回字段、掩码规则、`pagination` 结构不变（唯一细微差异是显式 `ORDER BY inner_id ASC` 使默认返回顺序固定为主键序，与原 InnoDB 自然序一致且更稳定）。
- **数据库 schema 增量与二进制兼容**：`key_suffix` 为纯新增列（默认 `''`）+ 非唯一索引，响应 JSON 不新增 `key_suffix` 字段。部署顺序必须**先执行升级 SQL 加列加索引、再启动新二进制**（新二进制启动时会先跑回填并校验列存在，漏加列则 fail-fast 退出）。列保留不删时回滚到旧二进制安全（已核对 `scanner.bind` 按 struct 字段绑定会忽略多余列；旧 `TAPIKeyParam` 不写新列则走默认值 `''`）。
- **无配置导出/数据面影响**：不触碰 `model/imods`、`model/iversion_control` 导出格式（导出基于 `APIKeyParam` 业务字段，不含新增的存储辅助列），无需与 `bfe/`、`conf-agent` 协同发版。
- **发布顺序与当前前端表现**：本次只发布 `ai-gateway-api`（按「先执行 `database` 升级 SQL → 再启动新版 `ai-gateway-api`」顺序）。后端与现有未改代码的前端完全兼容：旧前端不带新参数、走 `client-filter` 当页筛选，表现与本次上线前一致、无报错；若后续前端迭代接入新参数，旧后端不认识新参数会忽略之（因此后续前端发布也应在后端之后）。

### 7.2 风险与缓解

| 风险 | 说明 | 缓解 |
|---|---|---|
| map 传给旧 `QueryList` 静默丢条件 | `struct2map` 对 map 返回 `nil`，一旦接错函数即全表泄露查询结果 | 新增独立的 `QueryListMap` / `TAPIKeyListByMap` 命名，不复用 `QueryList`；DAO 单测断言生成 SQL 含 `WHERE product_name = ?` 等全部条件 |
| `COALESCE` 字段表达式与 `splitKey` 空格解析 | gendry `splitKey` 按第一个空格切分字段与操作符；`COALESCE(col, 0)` 若逗号后带空格会被错误切开 | 字段表达式固定写成无空格 `COALESCE(quota_plan_id,0)`；单测断言编译 SQL 与参数（详见 design-changes §3.5 与 §4.1） |
| 漏跑升级 SQL 就启动新二进制 | 新代码读写 `key_suffix` 列，未加列时运行期 INSERT/SELECT 会报 `Unknown column` | 启动回填首批查询立即发现缺列并 **fail-fast 退出**，错误信息明确指引先执行 `database/db_ddl_upgrade_key_suffix.sql`（与 `CheckEncryptedColumnTypes` 启动前检查理念一致） |
| 回填中途失败或进程崩溃 | 部分行 `key_suffix` 已填、部分仍为 `''` | 启动回填在 HTTP 监听前同步执行，失败则不启动（避免带病接客）；按 `inner_id` 游标推进、只更新未完成行，重启后幂等续跑，不会卡在同一批 |
| 用 SQL `RIGHT(api_key,4)` 回填密文列 | 会把密文尾 4 写进 `key_suffix`，导致尾号搜索查不到且与明文对不上 | 升级 SQL 只 `ADD COLUMN`/`ADD INDEX` 不回填；回填统一在 Go 内 `DecryptIfEnabled` 解密明文后计算尾 4 |
| 启动回填刷新老 Key 的 `update_time` | 回填需对 `api_keys` 执行 UPDATE：MySQL `ON UPDATE CURRENT_TIMESTAMP` 与 SQLite `AFTER UPDATE` 触发器都会把 `updated_at` 刷为当前时间（SQLite 触发器内自更新无法被外层显式赋值绕过） | 属一次性、仅针对待回填老行的元数据时间戳变化；在契约、`upgrade.md` 与风险说明中明示预期行为（`create_time` 不变、密钥明文/密文/配额/限流配置均不变）；单测断言 `create_time` 与密文 `api_key` 值不变 |
| 尾号碰撞导致误判单条 | 4 位字符空间有限，几千 Key 时同尾号常见 | 契约、UI 与测试明确 `key_suffix` 返回候选列表、`total` 可能 >1；用户结合 `id`/描述/Entity 进一步确认 |
| 只读角色按页面掩码值搜索无结果（`key` 完整匹配场景） | 只读列表 `key` 返回 `abcd********wxyz`，用户若复制含 `*` 的完整掩码串按 `key` 精确搜会得空列表 | `key_suffix` 已解决按可见尾 4 搜索的核心诉求；UI 提示「输入末尾 4 位或完整 Key」，完整匹配场景用 `id`/`description` 模糊辅助 |
| `LIKE` 特殊字符 `%`/`_` | 参数化防注入，但 `%`/`_` 会作为 SQL LIKE 通配符生效（与仓库 `mysqlreport` 等现有做法一致） | 文档明示通配符行为；如需字面匹配可在输入侧避免，后续单独 issue 引入统一 `ESCAPE` 封装，不在本次扩大改动 |
| `false` 筛选漏掉 NULL 外键行 | 无配额计划/无限流策略的 key 在 UI 显示为「有限」/「未启用」，纯 `IN` 会漏行 | 用 `COALESCE(col,0)` 哨兵方案把 `IS NULL` 并入 `IN`，并用单测/集成测试专门覆盖 NULL 外键 + `false` 场景 |
| 服务端排序翻页重复/漏行 | 若排序列存在大量同值（如 `enabled` 布尔值），分页边界不稳定 | 所有指定排序统一追加 `, inner_id ASC` 作为唯一二级键，强制默认 `ORDER BY inner_id ASC` |
| 请求竞态与多余请求 | 连续切换筛选/排序/翻页时慢响应可能覆盖新结果；`clearSearchConditions` 改动后增删改可能触发两次拉取 | 前端 `fetchData` 用自增请求序号忽略过期响应；`resetTableSearch` 与增删改回调收敛为每次操作只发一次列表请求 |

## 8. 后续实施步骤与文档同步计划（按 `ai-gateway-api-rd-workflow` skill 分 Phase 执行）

### 8.0 Phase 跟踪清单

- [x] **Phase 0**：需求与范围界定（含评审修订）——为 `GET /api-keys` 增加全表搜索/筛选/排序参数，并支持按 Key 末尾 4 位（`key_suffix`）检索。**最终代码范围按用户要求收敛为仅改 `ai-gateway-api` 后端代码（含 `api_keys` 表新增 `key_suffix` 列与普通索引、升级 SQL 与启动自动回填），不修改 `ai-gateway-web` 代码**；不改 InnerAPI 导出格式、不改已有表列、不影响 BFE 数据面。非平凡改动，方案文档见本目录。
- [x] **Phase 1**：`design-docs/modifications/2026-12-28-issue-341-api-key-list-server-filter/` 下三份文档已创建，并按评审结论修订（去掉 `keyword`、加入 `key_suffix` 明文列与启动回填方案）。
- [x] **Phase 2**：已更新 `design-docs/api-define/OpenAPI接口定义/api-keys.md` §2.2（新增 9 个 Query 参数含 `key_suffix`、互斥/尾号非唯一/升级回填说明、`total` 过滤口径、排序规则、422 说明）；`00-common.md` 与 InnerAPI 接口定义无需修改。
- [x] **Phase 3**：已更新 `design-docs/sys-design/` 四份文档：《接口层设计文档》（§4.2.4 列表筛选/排序约定 blockquote 与路由表、§4.4.6 `total` 同源自检）、《模型层设计文档》（§4.3.5 `APIKeyFilter` 新字段及说明、`APIKeyParam` 不含 `key_suffix` 的边界）、《存储层设计文档》（§2.2 `QueryListMap` 与 `Struct2Where` 防 map 坑、§2.3.2/§2.4 结构体与特殊 DAO、§3.3.2 `buildAPIKeyListWhere`/`key_suffix` 写入保护与启动回填）、《数据库设计文档》（§6.1 `key_suffix` DDL/索引/字段表及升级回填说明，顺带对齐了 `db_ddl.sql` 现有索引名与 `api_key varchar(255)` 现状）。未新增 `details/` 文档，`summary.md` 索引不变。
- [x] **Phase 4**：代码实现（仅 `ai-gateway-api` 代码，未改 `ai-gateway-web`）——DDL（`db_ddl.sql`/`db_ddl_sqlite.sql`）与 `database/db_ddl_upgrade_key_suffix.sql`/`upgrade.md`、DAO（`QueryListMap`/`TAPIKeyListByMap`/`TAPIKeyCountByMap`/`TAPIKeyListPendingKeySuffix`/3 个窄预查 + `table_api_keys_where.go` 的 `TAPIKeyBuildListWhere`）、`APIKeyFilter` 扩展、`storage/rdb/api_key`（`buildAPIKeyListWhere`/列表与 COUNT map 查询/`KeySuffix` 写入与部分更新保护/`suffix_backfill.go` 启动回填）、`main.go` 启动回填调用、`list.go` 参数与 422 校验。`api_key_test.go` 内嵌建表 DDL 补 `key_suffix` 列。`gofmt`、`go build ./...`、`go vet` 及受影响 6 包既有单测（`model/api_key`、`storage/rdb/api_key`、`dao`、`dao/internal`、`endpoints/openapi_v1/api_key`、`entity`）全部 PASS。
- [x] **Phase 5**：已补充后端单元测试（未改前端代码）：新增 `endpoints/openapi_v1/api_key/list_filter_test.go`（9 参数透传与 list/count filter 同源断言、默认值/空串归一、只读 `key_suffix` 掩码且响应 JSON 无 `key_suffix` 键、17 类 422 参数矩阵且断言 `PARAM:` 前缀及零查询调用）、`storage/rdb/api_key/list_filter_suffix_test.go`（`id`/`description` 模糊与 AND、`key` 精确哈希与 `%` 不通配、`key_suffix` 加密态与写路径 nil-skip 部分更新保护、关联 true/false 含 NULL 外键/预查空集 matchNone/多条件 AND、排序白名单与 `inner_id` tie-breaker 跨页无重无漏、`BackfillAPIKeySuffix` 密文+明文多批游标回填/幂等/`create_time` 与密文不变/缺列与坏密文 fail-fast、`keyLast4` 边界）、`storage/rdb/internal/dao/table_api_keys_map_test.go`（`QueryListMap` 投影与全列、map WHERE 不丢条件、`TAPIKeyCountByMap` 剥离分页排序且不修改调用方 map、`matchNone` 与 `COALESCE` 键）。环境无 `make`，用等价 `go test` 执行：`./model/... ./lib/... ./endpoints/...`、`./storage/...` 及全量 `go test -count=1 -p 1 ./...`（exit 0、0 FAIL）全部通过；model 语句覆盖率 **85.6% ≥ 70%**（临时 `model_coverage_tmp.out` 已删除）。新测试文件均带 License 头。
- [x] **Phase 6**：已完成 `test/integration/tests/api_key/design.md` 集成测试设计（先设计后代码，本 Phase 未写测试代码）：同步更新 §1 模块概述（含本次只改后端、不改前端与无 `keyword` 的说明）、§2 接口说明、§3 统计（查询列表 13→22、总计 56→65）、§5 目录结构（补登既有 `perf_count_test.go` 与新增 `server_filter_test.go` 规划）、§7.1~7.3（9 个新 Query 参数表、返回字段/过滤规则补充与 9 个新场景 `AK-2-014`~`AK-2-022` 总览）、§7.4.15~7.4.23（9 个用例的五步详细设计：跨页模糊、完整 Key 精确与边界、尾号多候选与 PATCH 部分更新保留、只读 `key_suffix` 掩码、422 矩阵与防明文泄漏及回读零变更、关联筛选 NULL 外键与参数区分、全表排序跨页稳定、独立实例重启启动回填端到端、加密态检索与 `sql_access` 预查 SQL 常数计数锁）、§7.4.24（隔离清理约定 + skill 12 项清单逐条自检表 + 10 条反面模式核对）。InnerAPI 导出未变，`tests/innerapi/` 的 `design.md` 无需更新。
- [x] **Phase 7**：已完成集成测试代码并跑通（未改前端代码）：在 `test/integration/tests/api_key/list/server_filter_test.go` 实现 `AK-2-014`~`AK-2-022` 全部 9 个用例（`TestAPIKeyListServerFilter` 内聚于独立测试函数跑共享 `sm` 并逐子用例建删独立 Entity，`TestAPIKeyListBackfillRestart` 与 `TestAPIKeyListEncryptedFilterPerf` 各自使用独立实例）。已先 `go build -o ai-gateway-api.exe .` 重建二进制（根目录原有的 #337 遗留同名二进制被覆盖更新、未删除）。响应 JSON 无新增字段，`schema/openapi` 预期无需修改（Phase 8 验证）。验证结果（直接取 `go test` 退出码）：SQLite（`AIAPI_FORCE_SQLITE=1`）下 `./tests/api_key/list/...` 全量（含既有 `AK-2-001`~`013` 与新增 `014`~`022`）**PASS exit=0**，新增用例在 SQLite 下连跑 **5 次（`-count=5`）全部 PASS exit=0**；MySQL（`AIAPI_MYSQL_DSN='root@tcp(127.0.0.1:3307)/'`）下 `./tests/api_key/list/...` 全量 **PASS exit=0**。调试中临时改过的 `testutil/server.go`、`stateful/sql_record.go`、`conf/ai_gateway_api_sqlite.toml` 均已 `git checkout` 还原、临时 `zz_diag_test.go` 已删除。同步把设计/预算文档修正为：list 与 COUNT 各执行 1 次预查（每类关联筛选每请求 2 条预查 SQL，常数级，最多 12 条总 SQL）、关联查询用 ASCII Entity 名称（符合 #308 小写字符集规则）、共享 DB 文件用例前置 `InitTestDB`/`SeedTestData`、fixture 写操作有限退避重试约定（查询与 422 断言绝不重试）。
- [x] **Phase 8**：已核对 `tests/schema/openapi/api_key.go`（`APIKeyListItemSchema`）与 `schema/innerapi`：本次列表响应 JSON 字段无增删（`key_suffix` 不在响应模型 `APIKeyParam` 中，`remaining_quota` 也按 #337 保持不输出），InnerAPI 导出字段无变化，**schema 定义文件零修改**（`git diff` 无 schema 文件改动）。已先重建 `ai-gateway-api.exe` 再执行 schema 测试（直接取 `go test` 退出码）：SQLite 下 `./tests/schema/...` 全部 **PASS exit=0**（`schema/openapi` 与 `schema/innerapi` 通过；`schema/report` 按自身约定因未设 `REPORT_MYSQL_DSN` 输出 `REPORT_MYSQL_DSN not set; skipping report schema integration tests.` 跳过，与本次改动无关）；MySQL（`127.0.0.1:3307`）下 `./tests/schema/openapi/... ./tests/schema/innerapi/...` **PASS exit=0**。临时日志已清理。
- [x] **Phase 9**：回归验证全部通过（Windows 无 `make`/`license-eye`，按 Makefile 口径用等价 `go test` 执行；集成测试统一 `-p 1` 串行避免 Windows 文件/DB 竞争；直接取 `go test` 退出码）：
  - **SQLite 集成回归（exit=0，0 FAIL）**：第一组 `./tests/api_key/...`（10 包）+ `./tests/innerapi/mod_api_key/...`（1 包）共 **11 包全 `ok`**；第二组 `./tests/entity/...`（10 包）+ `./tests/innerapi/rate_limit_policy/...`（1 包）+ `./tests/auth/readonly_admin/...`（1 包，含只读列表/详情掩码 `AUTH-16-010/011`）+ `./tests/secret_at_rest/...`（1 包，覆盖 keyring 加解密、reencrypt sweep 与启动 fail-fast 检查，验证 `main.go` 新增启动回填与加密启动链路共存无冲突）共 **14 包全 `ok`**；另 Phase 8 已跑 SQLite `./tests/schema/...` 全 PASS（`schema/report` 按约定未设 `REPORT_MYSQL_DSN` 跳过）。
  - **MySQL 集成回归（`127.0.0.1:3307`，exit=0，0 FAIL）**：`./tests/api_key/...` + `./tests/innerapi/mod_api_key/...` 共 **11 包全 `ok`**；`./tests/entity/delete/` 与 `./tests/auth/readonly_admin/` 均 `ok`；`./tests/schema/openapi/...` 与 `./tests/schema/innerapi/...` 均 `ok`；`-tags mysql` 的并发创建用例 **`TestAPIKey_CreateConcurrentMySQL` PASS**（并发 INSERT 新增 `key_suffix` 写入列无冲突/锁等待）。MySQL 下查询确认 `ai_gateway_it_%` 临时测试库 **0 残留**。
  - **增量升级脚本实测（MySQL）**：从 `HEAD:db_ddl.sql`（不含 `key_suffix`）过滤库级 `DROP/CREATE DATABASE` 与 `USE` 后导入独立临时库 `ai_gateway_ddl_upg_check_tmp`，再执行 `database/db_ddl_upgrade_key_suffix.sql` → **exit 0**；`information_schema` 核验 `key_suffix` 为 `varchar(4) NOT NULL DEFAULT ''`、`idx_product_name_key_suffix` 为 `NON_UNIQUE=1` 且列序为 `product_name,key_suffix`；临时库已 DROP 并复核 0 残留。（过程中首次用未加 `--default-character-set=utf8mb4` 且未过滤 `USE` 的 `mysql` CLI 跑旧 DDL 时误建了半成品 scratch 库 `open_bfe`（其 40 张表创建时间均为本次命令时刻），已 DROP 清理干净并复核 0 残留。）
  - **单元回归与覆盖率门禁**：`go test ./model/...` **exit=0**；`model/` 语句覆盖率 **85.6% ≥ 70%**（等价 `make test-model-cover-gate`）；全仓 `go test -count=1 -timeout 300s -p 1 ./...` **exit=0、0 FAIL**。临时覆盖率文件与 `/tmp` 下本次测试日志均已清理。
- [x] **Phase 10**：已完成收尾与总结——同步了代码注释与文档一致性（修正 `design-changes.md` §4.1 骨架签名为实际 `buildAPIKeyListWhere(dbCtx, filter, withPage)`、§7.2 补充正式用例指引；更新本文档顶部状态为已实施验证完成）；在 `design-changes.md` 末尾追加 §10《实施与验证记录》（交付范围调整、文件清单、与初稿差异、单测/集成/schema 清单、双后端验证结果汇总、Step 6 不沉淀 `details/` 的判断及遗留事项）；确认无残留临时文件、调试补丁均已还原、`ai-gateway-web` 工作区干净；全程未执行任何 `git commit`/`git push`。

### 8.1 原方案同步计划说明

后续实施时按 `design-docs/README.md` 六步法与 `AGENTS.md` 执行：

1. **Step 3（api-define）**：已在 Phase 2 更新 `design-docs/api-define/OpenAPI接口定义/api-keys.md` §2.2（9 个新参数、互斥与尾号非唯一语义、升级回填说明、422 场景说明）。
2. **Step 4（sys-design）**：
   - 《接口层设计文档.md》API-Key 列表条目：补充列表筛选参数（含 `key`/`key_suffix` 互斥与尾号规则）、`sort_by` 白名单与「禁止直接把外部 `sort_by` 拼入 `OrderBy`」约束；
   - 《模型层设计文档.md》`APIKeyFilter` 字段定义处补充新增筛选/排序字段（说明 `APIKeyParam` 不含 `key_suffix`、响应 JSON 不变）；
   - 《存储层设计文档.md》补充 `QueryListMap` / `TAPIKeyListByMap` / `TAPIKeyCountByMap` 约定、`COALESCE` 外键 `false` 筛选写法、`Struct2Where` 只接受 struct 的注意事项、`key_suffix` 列写入/部分更新保护及启动回填设计；
   - 《数据库设计文档.md》`api_keys` 表结构与索引清单补充 `key_suffix` 列和 `(product_name, key_suffix)` 普通联合索引，并注明升级脚本与回填方式；
   - 本次属于通用查询过滤扩展，不单独新增 `sys-design/details/` 文档，`summary.md` 索引不变。
3. **Step 5（代码与测试）**：按 `design-changes.md` 先 DAO → `storage/rdb/api_key` 与回填 → `model` filter 字段 → `main.go` → `endpoints`（已在 Phase 4 完成代码实现；**不修改 `ai-gateway-web` 前端文件**）。
4. **验证**：`go build ./...`、`go vet`、受影响包与全量 `go test ./...`（含 model 覆盖率 ≥70% 门禁）、SQLite（及可用环境下的 MySQL）集成测试，直接通过 HTTP 请求验证跨页 `id`/`description` 模糊搜索、`total` 与多页 ID 并集一致、`key` 精确哈希命中与密文不误配、`key_suffix` 尾号检索与 422 矩阵、`false` 含 NULL 外键、排序白名单 422 与多页排序无重无漏、只读掩码。前端界面当前仍受既有 `client-filter` 限制，属本次范围外的已知现状。

## 9. 回滚方案

- 后端：回滚 `main.go` 回填调用、`list.go`、`model/api_key` filter 字段、`storage/rdb/api_key` 及新增 DAO 函数对应提交即可。回滚到旧二进制时**保留 `api_keys.key_suffix` 列与索引不 DROP**（`key_suffix` 有默认值 `''`，旧代码 `SELECT *` 自动忽略多余列、`INSERT` 不写该列，已核实兼容）；无导出格式变更。
- 存量回滚前若已被新版本回填过 `key_suffix`，旧代码不读该列、无影响；`update_time` 首次回填刷新属元数据时间戳变化，回滚不逆转（`create_time` 与 Key 配置始终不变）。
- DDL 回滚（可选，非必须）：若确认不再回切新版本且需彻底清理，可在停服后手动 `DROP INDEX` / `DROP COLUMN`（MySQL 8 与 SQLite 3.35+ 支持），通常建议保留列不删以便随时切回。
- 前端：本次未修改 `ai-gateway-web` 代码，无前端回滚事项。
