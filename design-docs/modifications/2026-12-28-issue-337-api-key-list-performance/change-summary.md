# Issue #337：「API Key 管理」列表慢（N+1 查库 + 分页 total 全量重查）

> 状态：修复方案（待实施）。本文基于当前工作区 HEAD `357acb0` 逐行核对源码与 `ai-gateway-web` 当前实现编写，未包含已落地的代码改动或伪造的验证结果。

## 1. 问题来源

[rainway-ai-gateway/ai-gateway-api#337](https://github.com/rainway-ai-gateway/ai-gateway-api/issues/337)

> - 「API Key 管理」列表打开慢，AK 越多越慢；每次翻页/刷新都要数秒。
> - 服务端一次列表请求产生 O(N) 条 SQL 与 O(N) 次 Redis 访问（N 为 AK 总数，不是当前页条数）。
> - 根因：`FetchAPIKeyList` 对每个 key 调 `populateAssociatedData` 单查 4 类关联；endpoint `newResponse` 再逐 key 调 `GetRemainingQuota`；分页 `total` 用不带分页的 `FetchAPIKeyList` 再全量拉一遍取 `len`；老版本前端 `ApiKeyList.vue` 请求不带 `page/page_size`。
> - 建议：关联对象批量 IN 查询（或列表不展开）；去掉 `newResponse` 中 `GetRemainingQuota` 重复调用；`total` 用单独 `COUNT(*)`；前端默认带 `page/page_size`。

## 2. 当前代码核对（HEAD `357acb0`）

Issue 描述的四条根因在当前分支上**前三条完全成立，第四条需按 #303 之后的行为修正认知**：

| # | Issue 描述 | 当前代码核实结果 |
|---|---|---|
| 1 | 事务内逐 key 查 4 类关联（N+1 SQL） | **成立**。`model/api_key/api_key.go:207-220` 在 `txn.AtomExecute` 内对列表每个元素调 `populateAssociatedData`（`:261-318`），按非空 `QuotaPlanID` / `RateLimitPolicyID` / `RouteRulesID` / `EntityID` 分别单查 `FetchQuotaPlan` / `FetchRateLimitPolicy` / `FetchRouteRulesByID` / `FetchEntity`，最多 4 条 SQL/key，且拉长事务时长。页内条数记为 `P`（分页生效时 `P ≤ 100`）。 |
| 2 | `newResponse` 逐 key 调 `GetRemainingQuota`（N+1 Redis） | **成立**。`endpoints/openapi_v1/api_key/list.go:126-136` 对每个 `one.Key != nil` 调 `api_key.GetRemainingQuota`（`model/api_key/api_key.go:176-204`），底层 `quotaCache.GetRemaining` 是单 key `GET`（`model/quotacache/redis.go:45-60`）。而 `FetchAPIKeyList` 已在 `api_key.go:226` 调 `populateQuotaBalances`（`:381-424`）按 `unit` 分组批量 `BatchGetRemaining`（底层 `GetInt64Batch` 走 MGET，`bfe/bfe_util/redis_client/redis_bns.go:497`）填好了 `quota_plan.balance`。此外 `GetRemainingQuota` 出错会直接让列表/详情返回 500，与 model 层「Redis 失败仅 Warn 降级」的设计冲突。 |
| 3 | `total` 再跑一次不带分页的 `FetchAPIKeyList` | **成立，且是当前 HEAD 上 N 线性放大的主因**。`list.go:94-103` 复制 `filter` 后清空 `Page/PageSize` 再调 `APIKeyManager.FetchAPIKeyList`，取 `len(allList)`。这次调用会：① 查出全部 N 行；② 对全部 N 行做 `DecryptIfEnabled` 解密与 JSON 反序列化（`storage/rdb/api_key/api_key.go:141-196`）；③ 对全部 N 个 key 再跑一遍最多 4N 条关联 SQL；④ 对全部 N 个 key 跑一遍 `populateQuotaBalances`（`FetchAPIKeyList` 内部统一执行，即使只要 `len` 也照跑）。随后 `allList` 被整体丢弃。 |
| 4 | 前端不带 `page/page_size` 触发全量返回 | **当前后端已不会因此返回全量**。`list.go:71-82` 自 #303 起无条件调用 `xreq.ResolvePagination` 并把 `page=1/page_size=20` 写入 `filter.Page/PageSize`，DAO（`storage/rdb/api_key/api_key.go:120-123`）必然下推 `LIMIT/OFFSET`。因此老前端不传分页参数时，当前后端也只查第 1 页 20 条（但 `total` 分支仍会把全量 N 拉一遍，见上）。另外当前工作区 `ai-gateway-web`（分支 `v0.1.0-dev`，含提交 `7dc6927`）的 `src/modules/APIKey/components/ApiKeyList.vue:549` **已显式传** `{ page: this.page, page_size: this.pageSize }`（`:page-size="20"` 初始值，`:server-pagination="true"`）。 |

### 2.1 请求开销定量拆解（当前 HEAD，N = 账号 AK 总数，P = 页大小 ≤100，U = 配额单位种类数通常为 1~2）

- **SQL**：分页列表 `1` + 页内关联最多 `4P` + 全量 count 列表 `1` + 全量关联最多 `4N` = **最多 `2 + 4(N+P)` 条 SQL**（`P=20` 时约 `4N + 82`），分布在两次 `AtomExecute` 事务内。
- **应用 CPU / 内存**：解密并反序列化 `N + P` 行 API Key，分配并丢弃全量 `allList` 及全部关联对象。
- **Redis**：页内 `populateQuotaBalances` 的 `U` 次 `BatchGetRemaining`（MGET）+ `newResponse` 中最多 `P` 次单 key `GET` + 全量 `allList` 的 `populateQuotaBalances` 的 `U` 次 `BatchGetRemaining`（完全浪费）。

## 3. 目标与验收口径

1. **消除随 N 增长的开销**：`GET /open-api/v1/api-keys` 的 SQL 条数恒为常数级（默认 `P≤100` 且 `IN` 分块大小 500 时，最多 **6 条 SQL**：1 条分页列表 + 最多 4 条关联批量 `IN` + 1 条 `COUNT(*)`），与账号 AK 总量 `N` 无关；不再全量解密/物化非当前页数据。
2. **消除重复 Redis 读取**：endpoint 层不再逐 key 调 `GetRemainingQuota`；余额只由 model 层 `populateQuotaBalances` 批量 MGET 填充到 `quota_plan.balance`，每个请求不再产生 `P` 次 `GET`。
3. **保持对外契约不变**：接口路径、Query 参数、分页默认值与非法值 422 语义（#303）、过滤条件 `total` 口径、`list` 元素中 `quota_plan`（含 `balance`）/`rate_limit_policy`/`route_rules`/`entity` 的字段与非空默认值、`key` 的只读角色掩码规则均保持不变。
4. **关联缺失与错误语义不变**：关联 ID 对应记录不存在（返回 `nil`）不报错，保留原有默认占位对象；数据库真实查询错误仍向上返回错误；Redis 余额读取失败仍仅 Warn 日志降级、不阻塞列表主数据返回。
5. **不动数据面与配置导出**：只改 OpenAPI 查询链路及其直接复用的 model/storage 查询方法，不改表结构、不改 `mod-api-key` 等 InnerAPI 导出格式。

## 4. 关键决策（选型结论）

| 决策点 | 结论 | 理由 |
|---|---|---|
| 列表是否继续展开关联对象 | **继续完整展开，改为批量 `IN` 查询**（不裁剪字段） | 前端列表列直接读取 `quota_plan.balance.used`、`quota_plan.unlimited`、`rate_limit_policy.enabled`、`entity.name`（`ApiKeyList.vue:250-308`）；详情抽屉在 `fetchDetail` 返回前也以列表行 `currentData` 作为兜底展示（`ApiKeyView.vue:367-368`）。批量展开既保契约又消 N+1。 |
| `total` 计算方式 | **新增 `CountAPIKeyList` → DAO `TAPIKeyCount`（`SELECT count(*)`）** | 复用 `TProviderCount` 既有范式（`table_providers.go:149-178`）；复用 `newAPIKeyFilterToParam` 保证过滤条件与列表完全一致；不带 `LIMIT`、不进长事务、不查关联、不读 Redis。不改 `FetchAPIKeyList` 签名，避免波及其余调用方。 |
| 批量查询接口暴露方式 | **在 `model/api_key` 定义 4 个窄批量接口，`APIKeyManager` 内类型断言调用；断言不通过时回退原单查逻辑** | `shared.QuotaPlanParam` / `shared.RateLimitPolicyParam` 没有 `ID` 字段（`shared/types.go:33-41,79-82`），批量方法返回 `map[ID]Param` 最自然；不给 `shared.*Storager` 大接口加方法，避免改动 `icluster_conf`/`imods`/`entity`/`route_rules` 等 10+ 个无关包的测试 mock；也不改 `New*StoragerAdapter` 返回类型（避开 `model/quota` ↔ `model/api_key` 潜在循环依赖）。生产 adapter/storager 全部实现批量方法，回退分支仅服务于未实现批量方法的单测 mock。 |
| `newResponse` 去留 | **保留 `newResponse(ctx, list)` 函数与签名，仅删除 `GetRemainingQuota` 调用块**，继续处理只读角色 `xmask.Secret` 脱敏 | `one.go:62` 详情接口也复用 `newResponse`，保留签名可不改 `one.go`；详情 `balance` 已由 `FetchAPIKey` → `populateQuotaBalance` 填充。`remaining_quota` 处理见 `api-changes.md`。 |
| 顺带收益：`entity/delete.go` 引用检查 | **改用 `CountAPIKeyList`**（`endpoints/openapi_v1/entity/delete.go:63-71`） | 当前删除 Entity 前检查挂载 AK 会调 `FetchAPIKeyList` 把该 Entity 下全部 AK 及其 4 类关联、Redis 余额全拉一遍只为判断 `len > 0`；改用 count 只需 1 条 `COUNT(*)`，且其测试 fake 本来就要补 `CountAPIKeyList` 方法。 |

## 5. 修复后开销预算

以 `P=20`、`U=1`（单集群 Redis）为例：

| 资源 | 修复前（N=1000） | 修复后（任意 N） |
|---|---|---|
| SQL 条数 | 最多约 `2 + 4×(1000+20)` ≈ **4,082 条**（含全量 1,000 条的 4 类关联） | **最多 6 条**：1 分页 `SELECT` + 4 关联 `IN`（无对应 ID 集合则跳过，实际更少）+ 1 `SELECT count(*)` |
| 事务内 SQL | 最多约 `2 + 4(N+P)` 条，全量扫描拉长读事务 | 最多 5 条走主键/唯一索引的短查询 |
| API Key 行解密次数 | `N + P`（约 1020 次） | `P`（20 次） |
| Redis 往返 | `2U` 次 MGET + `P` 次 `GET`（其中 `P` 次 GET 与全量 MGET 纯属重复/浪费） | `U` 次 MGET（内部每 Redis 集群一条 `MGET`），**0 次单 key `GET`** |

## 6. 影响范围与文件清单（实施时）

| 层级 | 文件 | 改动概述 |
|---|---|---|
| OpenAPI | `endpoints/openapi_v1/api_key/list.go` | `total` 改用 `APIKeyManager.CountAPIKeyList`；`newResponse` 删除 `GetRemainingQuota` 调用块，只保留只读掩码 |
| OpenAPI（顺带） | `endpoints/openapi_v1/entity/delete.go` | 挂载检查改用 `CountAPIKeyList` |
| Model | `model/api_key/api_key.go` | `APIKeyStorager` 增加 `CountAPIKeyList`；`APIKeyManager` 增加 `CountAPIKeyList`；`FetchAPIKeyList` 事务内改调 `populateAssociatedDataBatch`（含窄批量接口定义、ID 去重与分块、默认值初始化、`QuotaPlan` 按值拷贝防指针共享、非批量实现回退） |
| Model / adapter | `model/quota/quota_plan.go`（`QuotaPlanFilter.IDs` + adapter `FetchQuotaPlansByIDs` + 抽取单/批共用转换函数）<br>`model/rate_limit_policy/rate_limit_policy.go`（`RateLimitPolicyFilter.IDs` + adapter `FetchRateLimitPoliciesByIDs` + 共用转换函数）<br>`model/entity/entity.go`（`EntityFilter.EntityIDs`）<br>`model/entity/entity_manager.go`（adapter `FetchEntitiesByIDs` + 共用转换函数） | 实现批量方法，内部调用既有 `Fetch*List` / `FetchEntityList`；单条 `Fetch*` 与批量方法共用同一 `toShared*` 转换函数，保证 JSON 字段/空切片形态逐字节一致 |
| Storage | `storage/rdb/api_key/api_key.go` | 实现 `CountAPIKeyList`（清空 `Page/PageSize` 后复用 `newAPIKeyFilterToParam`） |
| Storage / DAO | `storage/rdb/internal/dao/table_api_keys.go`（`TAPIKeyCount`）<br>`storage/rdb/internal/dao/table_quota_plans.go`（`IDs []int64 \`db:"id,in"\``）<br>`storage/rdb/internal/dao/table_rate_limit_policies.go`（`IDs`）<br>`storage/rdb/internal/dao/table_route_rules.go`（`IDs`）<br>`storage/rdb/internal/dao/table_entities.go`（`EntityIDs []string \`db:"entity_id,in"\``） | `TAPIKeyCount` 仿 `TProviderCount` 并显式剥离 `Limit`/`OrderBy`；各 Param 增加 `,in` 字段（与单值 `ID` 互斥使用，批量时单值 `ID` 留 nil） |
| Storage（关联实现） | `storage/rdb/quota/quota_plan.go`（`quotaPlanFilterToParam` 映射 `IDs`）<br>`storage/rdb/rate_limit_policy/rate_limit_policy.go`（`rateLimitPolicyFilterToParam` 映射 `IDs`）<br>`storage/rdb/entity/entity.go`（`entityFilterToParam` 映射 `EntityIDs` 且纳入 `hasCondition`）<br>`storage/rdb/route_rules/route_rules.go`（实现 `FetchRouteRulesByIDs`，用 `dao.TRouteRulesList` + 既有 `routeRulesDataToParam`） | 全部走已有索引：`quota_plans`/`rate_limit_policies`/`route_rules` 主键 `id`、`entities.uk_entity_id(entity_id)`；`api_keys` 已有 `uk_id(id)`、`idx_product_name(product_name)`、`idx_entity_id(entity_id)`，无需 DDL/索引变更 |
| 测试 mock | 8 处实现 `api_key.APIKeyStorager` 的测试 fake（5 处有 `var _` 编译断言 + `endpoints/innerapi_v1/{ai_route,mod_api_key,rate_limit_policy}/export_test.go` 3 处直接传构造器） | 补 `CountAPIKeyList`（3~5 行回调式 fake）；`model/api_key` 内新增专用批量 fake 或让 fake 批量方法在无批量回调时回退单查回调，避免旧用例语义变化 |

## 7. 前端与跨仓核查结论

- 当前工作区 `ai-gateway-web`（`v0.1.0-dev`）的 `ApiKeyList.vue` **已满足服务端分页**：`fetchData()` 传 `page/page_size`（`:549`），使用 `pagination.total`（`:556`），列表列只消费 `quota_plan.balance`、`rate_limit_policy.enabled`、`entity.name`，不消费顶层 `remaining_quota`。
- 老版本前端（如 issue 提到的 v0.11.0 `ApiKeyList.vue` 不带分页参数）在当前后端上会被强制按 `page=1&page_size=20` 返回；其副作用是「老前端若期望一次拿全量渲染表格，只能看到前 20 条」，但**不会再触发全量展开 SQL 风暴**。服务端本修复上线后，老前端请求也走同样的 O(1) SQL 路径，无雪崩风险。
- 因此 **`ai-gateway-web` 无需为本 issue 修改代码**；只需发布说明确认部署前端为已带 `server-pagination` 的版本（当前分支已包含），老前端仅存在分页交互差异，不属于服务端性能阻塞项。
- `design-docs/modifications/2026-11-03-issue-303-default-pagination/` 中提到的 `Clusters/index.vue` 无参拉 `api-keys` 的情况，在当前 `ai-gateway-web` 源码中已不存在（全仓 grep `api-keys` 仅剩 `APIKey` 模块与按 `{id}` 访问的 `RouteTable`）。

## 8. 风险与缓解

| 风险 | 说明 | 缓解 |
|---|---|---|
| 批量 `QuotaPlanParam` 指针共享导致余额互覆 | 若两个 key 指向同一 `QuotaPlanID`，直接赋 map 中同一指针，后续 `populateQuotaBalances`/`fillQuotaBalance` 原地写 `Balance` 会互相覆盖（且不同 key 在 Redis 中的余额 key 不同） | `populateAssociatedDataBatch` 命中 `QuotaPlan` map 后**按值拷贝结构体**再赋给每个 `APIKeyParam`（详见 design-changes §3.4），并加多 key 共享 plan ID 的单测 |
| 空 ID 集合生成非法 `IN ()` | `reflect` 对非 nil 空切片 `IsZero()` 为 false，会把 `"id in": []` 传给 gendry | ID 去重后若集合为空直接跳过对应查询；单测覆盖空列表与全部外键为 nil 的列表 |
| `entityFilterToParam` 提前返回 `nil` | 该函数 `!hasCondition` 时返回 `nil`（`storage/rdb/entity/entity.go:119-124`），漏加 `EntityIDs` 会导致条件被吞、全表扫描 | 必须把 `len(filter.EntityIDs) > 0` 加入 `hasCondition`，并加 DAO 单测验证生成 SQL 含 `entity_id IN (...)` |
| `total` 与 `list` 非同一事务快照 | `COUNT(*)` 与分页 `SELECT` 分开执行，并发增删时 `total` 可能瞬时相差少量条数 | 属列表分页通用最终一致语义（`provider` 现有实现同样如此，`storage/rdb/provider/provider.go:150-156`）；可接受，文档注明 |
| Redis MGET 既有空值行为 | 既有 `BatchGetRemaining` 底层 `GetInt64Batch` 用 `redis.Int64s` 解析 `MGET`，若某 key 在 Redis 缺失产生 nil 元素可能使整批报错（`redis_bns.go:526`）。这是 `populateQuotaBalances` **既有**行为，本次不扩大范围改 `bfe`/`quotacache`；移除 `GetRemainingQuota` 后，Redis 报错不再导致接口 500（仅 Warn 降级），行为只会更稳 | 在 `model/quotacache` 或后续 issue 单独评估 MGET nil 元素兼容；本 issue 通过单测覆盖 `BatchGetRemaining` 返回 error 时列表仍 200 且返回主数据 |

## 9. 数据面影响与兼容性说明

### 9.1 数据面（BFE / Conf Agent / InnerAPI 导出）

- **无数据面影响**。本次只改 OpenAPI 只读查询 `GET /open-api/v1/api-keys`（以及 `GET /api-keys/{id}` 响应中的冗余字段省略、Entity 删除前的内部计数检查），不改任何写路径、不改数据库表结构与索引、不改 InnerAPI `/configs/mod-api-key` 等导出格式与内容。
- BFE 消费的 `token_rule.data`、限流/配额配置、路由规则配置均不经过 `APIKeyManager.FetchAPIKeyList` 的 HTTP `list.go` 链路，无需通知 `bfe` 或 `conf-agent` 协同改动。

### 9.2 兼容性

- 接口路径、Query 参数、默认值与校验规则（非法分页参数 422）、响应 `pagination` 数值口径、`list` 内文档化字段均向后兼容。
- 唯一响应差异为未文档化且前端未使用的顶层 `remaining_quota` 不再返回；Redis 故障时由 500 改为按 model 既有设计降级返回主数据。详见 `api-changes.md` §3。
- `ai-gateway-web` 当前分支已传 `page/page_size`，无需跨仓代码改动。

## 10. 待实现清单（按 rd-workflow Skill 后续 Phase 跟踪）

- [x] **Phase 2**：已更新 `design-docs/api-define/OpenAPI接口定义/api-keys.md` §2.2 与 §2.3（明确 `quota_plan.balance` 实时余额来源，明确不返回顶层 `remaining_quota`；Query 参数表、默认值、校验与分页结构不变）。
- [x] **Phase 3**：已同步 `design-docs/sys-design/` 下《模型层设计文档》（§3.5 适配器、§4.3.5 `APIKeyParam`/`APIKeyStorager` 签名修正与批量预加载说明、§5.2 查询流程）、《存储层设计文档》（§2.4 特殊 DAO、`IN` 字段与 `hasCondition` 约定、§3.3.2 `CountAPIKeyList`）、《接口层设计文档》（§4.2.4 API-Key 性能约束与 `remaining_quota` 说明、§4.4.6 `total` 统计约定）。未新增 `details/` 文档，`summary.md` 索引无需变更。
- [x] **Phase 4**：已完成代码实现（DAO `TAPIKeyCount` 与 `,in` 字段、Storage `CountAPIKeyList` 与关联批量查询、Model Filter/adapter 批量方法、`APIKeyManager.populateAssociatedDataBatch` 与 `CountAPIKeyList`、`list.go` 与 `entity/delete.go` 接线、5 处 fake 编译补齐；另给 `entity.EntityFilter.EntityIDs` 加 `form:"-"` 防 query 绑定）。`go build ./...`、`go vet` 及 16 个受影响包既有单测全部通过。
- [x] **Phase 5**：已补充单元测试（`model/api_key/api_key_list_batch_test.go` 批量零单查/去重/默认值/指针隔离/500 分块/错误与 Redis 降级/回退分支/Count、`api_key_list_wiring_test.go` 生产 adapter 批量接口运行时断言与零单查验证、`model/quota/adapters_batch_test.go`、`model/entity/entity_adapter_batch_test.go`、SQLite 实库测试 `CountAPIKeyList`/`FetchEntityList` `IN`/`FetchRouteRulesByIDs`、endpoint `list_test.go` `COUNT(*)` 接线/零单查 Redis/只读掩码）；8 处 fake 补齐 `CountAPIKeyList`。环境无 `make`，用等价 `go test` 命令执行：`./model/... ./lib/...`（全量 PASS）、`./endpoints/... ./storage/rdb/...`（全量 PASS）、model 覆盖率 **85.6% ≥ 70%**（临时 `model_coverage.out` 已删除）。
- [x] **Phase 6**：已按 `ai-gateway-api-integration-test-design` 12 项清单与反面模式自检后更新 `test/integration/tests/api_key/design.md`：§1 模块概述、§3 统计（列表 3→11，合计修正为 54）、§7.2.2 字段说明、§7.3 场景总览（补登既有 AK-2-004~007 + 新增 AK-2-008~011）、§7.4 详细设计（补登 7.4.4~7.4.7 既有用例设计 + 新增 7.4.8~7.4.11 完整五步设计 + 7.4.12 数据隔离/清理约定）。核对结论：`entity/delete` 两分支已由 E-6-001/E-6-003 覆盖无需新增编号；只读掩码已由 AUTH-16-010/011 覆盖；InnerAPI 导出未涉及；Schema 无字段变更。
- [x] **Phase 7**：已先重建 `ai-gateway-api.exe`（测试进程实际使用根目录该二进制），在 `tests/api_key/list/list_test.go` 实现 `AK-2-008`~`AK-2-011`（在 `TestAPIKey_List` 内既有 001~007 后顺序执行，统一挂载独立 Entity 过滤隔离并由组级 `t.Cleanup` 清理全部 key/entity/entity_type）。SQLite 后端下 `tests/api_key/list`（含 001~007 与新增 008~011）及 `tests/entity/delete` 全部 PASS。Schema 已核实 `APIKeyListItemSchema` 无需修改（无新增字段，校验器不拒绝额外字段，移除非契约字段不触发必填缺失）。
- [x] **Phase 8**：`APIKeyListItemSchema` / InnerAPI schema 均无字段声明变更；已用最新二进制在 SQLite 后端运行 `AIAPI_FORCE_SQLITE=1 go test -count=1 -timeout 300s ./tests/schema/...`：`schema/openapi`（含 `api_keys`）、`schema/innerapi`（含 `mod_api_key`）全部 PASS，`schema/report` 因未设置 `REPORT_MYSQL_DSN` 按其自身约定跳过（与本次改动无关）。
- [x] **Phase 9**：回归验证全部通过（SQLite 后端，`-p 1` 串行包执行避免 Windows 日志占用）：`./tests/api_key/...`（10 包）+ `./tests/innerapi/mod_api_key/...`（1 包）全 `ok`；`./tests/entity/...`（10 包）+ `./tests/innerapi/rate_limit_policy/...`（1 包）+ `./tests/auth/readonly_admin/...`（1 包，含列表/详情掩码 AUTH-16-010/011）全 `ok`；全量单元 `go test -count=1 -timeout 300s ./...` → **exit 0，110 包 `ok`，0 FAIL**（`make` 在 Windows Git Bash 不可用，以等价 `go test` 执行）。
- [x] **Phase 10**：已完成收尾与总结——同步了 `design-changes.md` §6.2 集成用例表并追加 §11 实施与验证记录；确认代码注释、`api-keys.md` 与 sys-design 文档均与新行为一致；清理了测试二进制与覆盖率临时文件；未执行任何 `git commit`/`git push`。

## 11.1 性能集成测试与 MySQL 回归补充（2026-12-28）

应审查要求，额外补充了**进程级性能回归测试**（不依赖易抖动的墙钟耗时断言）：
- `test/integration/tests/api_key/list/perf_count_test.go`（`TestAPIKeyListPerformanceCounts`）：`AK-2-012` 通过 `sql_access` Prometheus 指标差值断言每次请求精确 1 条分页 SELECT、1 条 `COUNT(*)`、4 类关联各 1 条 `IN` 查询，且 `page_size=1` 与 `20` 增量完全一致；`AK-2-013` 通过 `miniredis.CommandCount()` 断言每次请求精确 1 次 MGET 且无单 key `GET`。设计已同步登记到 `test/integration/tests/api_key/design.md`（§7.3、§7.4.13~14）。
- 配套代码小改：`TAPIKeyCount` 补充 `SQLRecord` 计时与指标上报，使 `COUNT(*)` 也出现在 `sql_access` 监控指标中（有单测断言增量为 1）。
- 已使用本机 127.0.0.1:3307 的 MySQL 8.4.9 实例（`AIAPI_MYSQL_DSN='root@tcp(127.0.0.1:3307)/'`）跑通：MySQL 下新增正确性 + 性能测试、`tests/api_key/...` 等相关 23 包回归、`-tags mysql` 并发创建用例以及 `./tests/schema/...`；性能计数测试在 SQLite 与 MySQL 下各连跑 3 次全部稳定通过。

### 11.1.1 优化前后实测延迟对比（本机 MySQL 8.4.9）

临时基准方法（测完已清理临时测试文件与二进制）：用 `git archive HEAD` 导出未修改基线源码编译 `before.exe`，用当前工作区编译 `after.exe`；两者分别通过 `testutil.StartServer()` 在本地 MySQL 8.4.9（`127.0.0.1:3307`）上启动独立实例（各自全新独立数据库、内置 miniredis），通过 OpenAPI 灌入相同数量（100 / 500 / 1000）的 API Key（每个均关联有限额 `total_token` 配额计划、TPM 限流策略、非空路由规则与 Entity，并写入 Redis 剩余量 `8000`）。请求场景为 `GET /open-api/v1/api-keys?page=1&page_size=20`（不带 `entity_id` 过滤，每次响应 `total` 校验等于当前 N），先预热 3 次再串行测量 15 次，报告客户端端到端 HTTP 耗时（均值 / 中位数 / P95）：

| 账号 AK 总量 N | 优化前均值 / 中位数 / P95 (ms) | 优化后均值 / 中位数 / P95 (ms) | 平均耗时倍数 | 平均延迟下降 |
|---|---|---|---|---|
| 100 | 305.60 / 304.30 / 330.33 | 8.66 / 8.68 / 9.87 | **约 35.3×** | **约 97.2%** |
| 500 | 1184.42 / 1168.72 / 1244.95 | 9.38 / 8.91 / 12.50 | **约 126.3×** | **约 99.2%** |
| 1000 | 2504.62 / 2424.99 / 2623.83 | 10.76 / 10.75 / 11.68 | **约 232.8×** | **约 99.6%** |

趋势与查询计数实测一致：优化前耗时随 N 近似线性增长（100→1000 放大 10 倍，平均耗时从 305.6ms 增至 2504.6ms，约 8.2 倍），因为每次 `total` 都对全量 N 条做了关联展开；优化后 SQL 固定 6 条、Redis 固定按 unit 分组 MGET，N 增长 10 倍时平均延迟稳定在约 9~11ms 区间。

环境说明（用于理解数字绝对值）：Windows 本机回环 HTTP、MySQL 在 `127.0.0.1:3307`、Redis 为测试进程内置的 miniredis（本机内存，生产外网 Redis 的 MGET 网络 RTT 会比 miniredis 略高，但单请求也只有 1 次 MGET）；单次测量为 15 个串行请求样本。

## 11. 回滚方案

改动集中在只读查询链路，无表结构、无配置格式、无写路径变更。回滚只需还原 `list.go`、`model/api_key/api_key.go` 及新增 DAO/adapter 方法对应提交（或仅将 `list.go` 的 `CountAPIKeyList` 与 model 的批量填充切回原实现）；`CountAPIKeyList` 与批量方法保留在代码中不影响其它接口。
