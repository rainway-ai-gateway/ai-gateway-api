# Entity 列表性能优化变更摘要：`GET /entities` COUNT(*) 计数与关联批量预加载

> 来源：内部性能核查（用户在 Issue #341 后端完成后提出对 `/entities` 的类似优化评估，确认 `/entities` 存在 #337 同款 N+1 与全量物化计数问题，决定立专项优化）。
>
> 状态：**已完成实施与验证（Phase 0~10 全部完成）**。本文基于当前工作区 `ai-gateway-api` HEAD `49979dc`（含已推送的 #341 改动与 #337 批量预加载成果）编写，全部代码、文档与测试改动均已落地并通过验证；尚未执行 git commit/push。
>
> 配套文档：[api-changes.md](./api-changes.md)、[design-changes.md](./design-changes.md)

## 1. 背景与目标定位

Issue #337 修复了 `/api-keys` 列表的「逐 key 单查 4 类关联 + 分页 `total` 全量重查展开」问题，但当时未覆盖 `GET /open-api/v1/entities`。用户随后问 `/entities` 是否也要做类似优化，核查后结论分为两层：

1. **不需要做 #341 式的「服务端全表搜索/前端去 `client-filter`」改造**（而且绝不能改无参默认全量）：
   > **范围微调记录（Phase 7 实施期新增）**：Phase 7 新写的空串分页契约用例在测试阶段抓出一个**已存在的真实产品 bug**——`entity/list.go` 与 `entity_type/list.go` 在 `OptionalPagination` 返回 `paginated=false`（未传或空串 `?page=&page_size=`）时，只做了 `if paginated` 赋值、漏写 `else` 清空指针，导致 `BindForm` 绑定出的非 nil `0` 指针传入 storage 拼出 `LIMIT 0,0` 返回空列表（违反代码注释、`entities.md`/`entity-types.md` 的「空串参数按未传处理」合同）。按 skill「断言以合同为唯一依据」与「同族接口对齐回归」原则，本变更顺带修复这两处 `else` 清空 `filter.Page = nil; filter.PageSize = nil`（全局仅这两个 endpoint 调用 `OptionalPagination`），并补了 `entity` 单测与 `entity_type` 集成用例 `ET-2-007`。无其他 `/entity-types` 查询逻辑改动。
   - 前端 `ai-gateway-web/src/modules/Entity/components/EntityList.vue:28-35` 的 `pageTable` **既没有 `server-pagination` 也没有 `client-filter`**，`fetchData()`（`:401-410`）调 `GET /entities` **不带 `page`/`page_size`**。`pageTable` 默认纯前端模式，拿到全量 `tableData` 后在本地分页、列搜索和排序，**页面搜索/排序本来就是全表生效的**，不存在 #341「只搜当前 20 条」的缺陷。`EntityTypeList.vue` 同理。
   - `/entities` 的「无参返回全部匹配记录」是 `2026-11-04-entity-lists-unbounded-default`（#303 后续修订）专门恢复的产品契约，被多处前端功能直接依赖：
     - `EntityList.vue:414` 列表主数据及传给 `EntityUpsert`/`EntityView` 的父级选择/树结构列表；
     - `APIKey/components/Upsert.vue:1053` API-Key 编辑页 Entity 下拉；
     - `RouteTable/index.vue:273` 路由表 `entity:<id>` → 名称映射；
     - `Clusters/index.vue:422` 集群表名称映射。
   - `EntityFilter.Name`（Query `name`）当前映射为 `name = ?` **精确等值**（`storage/rdb/entity/entity.go:130`），且 `entity/create.go:77` 的同名冲突检查复用它。不能把 `name` 改成模糊 LIKE。
2. **确实存在 #337 同款的「N+1 关联单查 + 二次全量物化算 `total`」性能问题**，本次聚焦解决这一纯后端内部性能问题，**保持对外 API 契约完全不变**。

## 2. 当前代码核对（HEAD `49979dc`）

| # | 问题点 | 源码证据与开销 |
|---|---|---|
| 1 | 显式分页时 `total` 二次全量拉取 | `endpoints/openapi_v1/entity/list.go:68-79`：`paginated` 为 true（传了 `page` 或 `page_size`）时，复制 `filter` 清空 `Page/PageSize` 再完整调用 `EntityManager.FetchEntityList`，仅取 `len(allList)`。这次调用同样会走 Model 层关联单查与 Redis 余额填充，随后整表 `allList` 被丢弃。无参路径不会跑第二次（`total=len(list)`），问题在显式分页路径。 |
| 2 | `EntityManager.FetchEntityList` 事务内逐行单查 3 类关联（N+1） | `model/entity/entity_manager.go:227-251` 在 `txn.AtomExecute` 内对 `list` 循环调用 `populateAssociatedData`（`:551-596`）：按非空 `QuotaPlanID`/`RateLimitPolicyID`/`RouteRulesID` 分别单查 `FetchQuotaPlan`/`FetchRateLimitPolicy`/`FetchRouteRulesByID`，**每个 Entity 最多 3 条关联 SELECT**。外键为非空默认关联（Entity 默认创建配额计划）时几乎每行都会触发。 |
| 3 | 全量 `allList` 额外做 Redis 余额 MGET 与 JSON 解析 | `FetchEntityList` 事务外调用 `populateQuotaBalances`（`:660-706`，按 `unit` 分组 `BatchGetRemaining` MGET，以 `*one.EntityID` 为余额键）；列表行 JSON 字段 `allow_models`/`block_models` 反序列化也在 `entityParamToData` 中全量执行。count 那次调用做的关联与余额计算结果全部丢弃。 |
| 4 | 三个 endpoint 为「判断存在/重名」全量展开关联 | ① `endpoints/openapi_v1/entity/delete.go:55-59`：查 `ParentID` 全部子 Entity 并展开关联 + 读余额，只为判断 `len(children) > 0`（对比同文件 `:61-66` API-Key 挂载检查已在 #337 改用 `CountAPIKeyList`！）；② `endpoints/openapi_v1/entity_type/delete.go:60-66`：查 `Type` 下全部 Entity 并展开关联 + 读余额，只为 `len > 0`；③ `endpoints/openapi_v1/entity/create.go:77-81`：按 `Type + Name` 查重也调 `FetchEntityList` 完整展开关联和余额。 |
| 5 | 无显式默认排序 | `storage/rdb/entity/entity.go:78` `TEntityList` 的 `OrderBy` 为空；无参全量与显式分页均无显式 `ORDER BY`，深分页下依赖 InnoDB 聚簇序隐式顺序。 |
| 6 | `entities.md` 文档描述过时 | `design-docs/api-define/OpenAPI接口定义/entities.md` §2.2 写 `quota_plan`「不含balance字段」，但 `populateQuotaBalances` 实际填充了 `balance`，且前端 `EntityList.vue:167` 的配额列就读 `quota_plan.balance.used`（代码行为已如此，属于文档滞后）。 |

### 2.1 现有基础设施可直接复用（本次成本比 #337 小很多）

- **3 类批量查询方法 #337 已全部实现，生产 wiring 均已就绪**（`stateful/container/rdb/components.go:321-328`）：
  - `m.quotaPlanStorager` 传入的是 `quota.NewQuotaPlanStoragerAdapter(...)`（`*quotaPlanStoragerAdapter` 已实现 `FetchQuotaPlansByIDs(ctx, ids []int64) (map[int64]*shared.QuotaPlanParam, error)`，`model/quota/quota_plan.go:100`）；
  - `m.rateLimitPolicyStorager` 传入的是 `rate_limit_policy.NewRateLimitPolicyStoragerAdapter(...)`（已实现 `FetchRateLimitPoliciesByIDs(ctx, ids []int64) (map[int64]*shared.RateLimitPolicyParam, error)`，`model/rate_limit_policy/rate_limit_policy.go:173`）；
  - `m.routeRulesStorager` 传入的是 `container.RouteRulesStorager`（具体类型 `*route_rules.RouteRulesStorager` 已实现 `FetchRouteRulesByIDs(ctx, ids []int64) (map[int64]*shared.RouteRulesParam, error)`，`storage/rdb/route_rules/route_rules.go:126`）。
  - 以上三者的 DAO 底层 `IN` 字段（`table_quota_plans.go`/`table_rate_limit_policies.go`/`table_route_rules.go` 的 `IDs ... \`db:"id,in"\``）也已在 #337 建好。**本次不需要改 `model/quota`、`model/rate_limit_policy`、`storage/rdb/route_rules` 或它们的 DAO/批量 SQL。**
- `EntityStorager` 接口无独立 `CountEntityList` 方法；`EntityManager` 为具体结构体，`container.EntityManager` 为 `*entity.EntityManager`，给 `EntityManager` 新增方法不需要改任何 Manager 接口。

### 2.2 `populateAssociatedData` 单查语义细节（批量改造必须逐字段对齐）

读源码 `:551-596` 得到原单查精确行为（与 `api_key` 有细微差异，不能照搬 `api_key` 的默认值规则）：

| 字段 | 默认值初始化（无对应外键或 storager 为 nil 时保持） | 外键非 nil 且 storager 非 nil 时查不到记录（返回 `nil`） | 查到记录时 |
|---|---|---|---|
| `QuotaPlan` | `&shared.QuotaPlanParam{}` | **`one.QuotaPlan = nil`**（无条件赋值覆盖默认对象） | 赋单查返回的独立指针，后续 `populateQuotaBalances` 填 `Balance` |
| `RateLimitPolicy` | `&shared.RateLimitPolicyParam{}` | **`one.RateLimitPolicy = nil`**（无条件赋值） | 赋单查返回指针 |
| `RouteRules` | `Enabled=false`（当 nil）、`Rules=[]`（当 nil）的 `RouteRulesParam` | **保留默认占位对象**（`if routeRules != nil` 才覆盖） | 赋查到的指针（其 `Enabled`/`Rules` 由 `routeRulesDataToParam` 决定，与批量 `FetchRouteRulesByIDs` 共用同一转换函数） |

> 注：`RouteRules` 默认块在单查函数里是无条件执行 `if Enabled==nil`/`if Rules==nil` 补齐（无论 `RouteRulesID` 是否非 nil），批量默认值初始化要放在查询回填**之前**并沿用同样规则；若查到的 `RouteRules` 的 `Rules` 为 nil，`routeRulesDataToParam` 单批转换一致即可，无需在批量回填后再对命中对象做不同于单查的改动——具体在实现时对单批两条路径的输出做逐字节 JSON 相等单测锁定。

## 3. 目标与验收口径

1. **消除随 `N` 线性放大的开销**：`GET /open-api/v1/entities` 显式分页（`page`/`page_size`）时，SQL 条数降为常数级（最多 **5 条 SQL**：1 条分页 SELECT + 1 条 `COUNT(*)` + 最多 3 条关联 `IN`；无对应外键 ID 集合时预加载查询跳过，实际更少），不再对全量匹配行做关联展开或 Redis 余额计算；解密/JSON 解析只针对当前页 `P` 行（Entity 不加密 Key，仅 `allow_models`/`block_models` JSON 解析）。无参全量路径只跑 1 次列表查询（批量 `IN`）+ 页内全量 1 组 MGET，无二次全量重查。
2. **消除 endpoint 层「为判断存在而全量展开」**：`entity/delete.go` 子节点检查、`entity_type/delete.go` 引用检查、`entity/create.go` 同名检查改为 `EntityManager.CountEntityList`（`SELECT count(*)`，0 关联查询、0 Redis），外部返回码/错误消息/409/冲突行为不变。
3. **响应 JSON 逐字段等价**：列表 `list` 元素全部字段（`id`/`name`/`description`/`type`/`parent_id`/`allow_models`/`block_models`/`quota_plan`（含 `balance`）/`rate_limit_policy`/`route_rules`/`create_time`/`update_time`）、空集合 `list=[]`（不返回 `null`）、关联默认/nil 形态均与修复前单查路径一致。
4. **对外分页与过滤契约零变化**：
   - 未传 `page` 且未传 `page_size`（含空串 `?page=`）：返回全部匹配记录，`pagination.page=1`、`page_size=total`（`total=0` 时 `page_size` 保持原逻辑为 0）；
   - 显式传 `page`/`page_size`：clamp 规则不变（`page<=0` 按 1，`page_size<1` 按 20，`page_size>100` 按 100——**不引入 422**，因为 `/entities` 是分页 clamp 接口不是 `/api-keys` 那种严格 422 接口）；
   - `id`/`name`/`type`/`parent_id`/`quota_plan_id`/`route_rules_id` 过滤条件与精确 `name` 语义不变；`total` 为过滤后总数与分页无关。
5. **默认排序稳定且不动写路径**：仅给 `FetchEntityList` 的分页/查询补默认 `ORDER BY id ASC`（当调用方未指定 `OrderBy` 时），不改变 `UpdateEntity`/`DeleteEntity` 的 WHERE 构造参数，也不新增任何新 Query 参数或 `sort_by` 参数（无服务端排序需求诉求，避免无谓扩张 API 面）。
6. **数据面与导出内容零变化**：InnerAPI 导出格式与字段内容不变（`imods` 导出调 `FetchEntityList` 内部实现变为批量预加载，结果内容必须保持一致）；数据库表结构与索引零变更；无前端代码变更；`model/` 覆盖率保持 ≥70%。

## 4. 关键决策（选型结论）

| 决策点 | 结论 | 理由 |
|---|---|---|
| 是否改前端或服务端筛选参数 | **不改前端、不新增筛选/排序 Query 参数** | 前端本就无参拉全量本地全表筛选/排序；无参全量是 5+ 处前端依赖的契约（#303 后续修订明确恢复）。本次纯消性能瓶颈 |
| `total` 计算 | 新增 `EntityManager.CountEntityList` → `EntityStorager.CountEntityList` → DAO `TEntityCount`（`SELECT count(*)`） | 复用 #337 `APIKeyManager.CountAPIKeyList` 成熟模式；`EntityStorager` 为本领域自有接口，直接加方法语义最清晰；`EntityManager` 是具体结构体所以 Manager 接口零变动。storage 层复用 `entityFilterToParam`（清空 `Page/PageSize`）保证与列表过滤 100% 同源 |
| 批量预加载接口暴露方式 | 在 `model/entity` 内定义 3 个非导出窄批量接口并做类型断言；**按类型各自回退到原单查逻辑**（复用原 `populateAssociatedData` 对应字段块或抽共用辅助函数） | 与 #337 `api_key` 完全一致的策略：不扩张 `shared.QuotaPlanStorager`/`RateLimitPolicyStorager`/`RouteRulesStorager` 大接口，避免无关包 mock 变动；生产三个实现已全支持批量；未实现批量的旧单测 mock 自动走回退原单查分支，**3 个关联 storager 的旧 fake 零改动** |
| 关联默认值/nil 回填语义 | 按 §2.2 表逐字段精确对齐（`QuotaPlan`/`RateLimitPolicy` 未命中赋 `nil`，`RouteRules` 未命中保留默认对象；`QuotaPlan` 命中后**按值拷贝**再赋给每个 Entity 且 `Balance` 重置为 nil 待统一填充） | `QuotaPlan` 值拷贝防多个 Entity 共享同一 `*QuotaPlanParam` 指针后 `populateQuotaBalances` 原地写 `Balance` 互相覆盖（与 #337 踩过并专门测试过的坑相同） |
| `FetchEntity` 详情单查路径 | **保留原 `populateAssociatedData` 单查路径不改**，只把 `FetchEntityList` 换成批量预加载 | 最小爆炸半径；单查函数仍是回退分支共用逻辑，且详情接口无 N+1 问题 |
| 默认排序 `ORDER BY id ASC` 位置 | 在 storage 的 `FetchEntityList` 中对转换后的 `param` 补 `OrderBy`（若 `where == nil` 则新建只含 `OrderBy` 的 param），**不放进 `entityFilterToParam` 默认主体** | 避免 `_orderby` 混入 `UpdateEntity`/`DeleteEntity` 的 WHERE 参数（虽然 gendry 会忽略特殊键，但隔离写路径最干净）；count DAO 显式剥离 `OrderBy` 双保险 |
| `EntityStorager` 测试 fake 改动 | 给 `EntityStorager` 接口加 `CountEntityList`，同步给 **9 处 fake 类型**补方法（精确清单见 §5） | 已逐一 grep 核实全部实现者（含 3 处 InnerAPI `export_test.go` 无 `var _` 断言的隐式实现者），不漏编译点 |
| `/entity-types` 的 count | **本次不改代码** | `EntityTypeManager.FetchEntityTypeList` 只是直调 storage 查询（无关联 N+1、无 Redis），二次全量仅多查一次无 `LIMIT` 的 Entity-Type 行，严重度低；作为后续可选小优化记录，避免扩大本次范围 |

## 5. 影响范围与文件清单（实施时）

### 5.1 代码与 DAO

| 层级 | 文件 | 改动概述 |
|---|---|---|
| OpenAPI | `endpoints/openapi_v1/entity/list.go` | `total` 在 `paginated` 时改调 `container.EntityManager.CountEntityList`（`int(total64)` 赋给 `Pagination.Total`，字段类型保持 `int` 不变）；无参路径保留 `total=len(list)` 与 `pageSize=total` 逻辑 |
| OpenAPI（存在性/重名检查） | `endpoints/openapi_v1/entity/delete.go`、`endpoints/openapi_v1/entity_type/delete.go`、`endpoints/openapi_v1/entity/create.go` | 三处 `FetchEntityList` + `len > 0` 改为 `CountEntityList` + `count > 0`（filter 参数不变），外部 409/556（`WrapDuplicateData`）/422 返回行为完全不变 |
| Model | `model/entity/entity.go`、`model/entity/entity_manager.go` | `EntityStorager` 增加 `CountEntityList(ctx context.Context, filter *EntityFilter) (int64, error)`；`EntityManager` 增加 `CountEntityList`（直接透传 `m.storager.CountEntityList`，不进显式事务、不查关联、不读 Redis）；新增 3 个窄批量接口与 `populateAssociatedDataBatch`（含按类型 fallback 单查、`QuotaPlan` 按值拷贝、ID 去重非空、按 500 分块），`FetchEntityList` 事务内循环改调它；`FetchEntity` 详情路径不变 |
| Storage | `storage/rdb/entity/entity.go` | 实现 `CountEntityList`（语义对标 #337 的 `CountAPIKeyList`：复制 filter 清 `Page/PageSize`，复用 `entityFilterToParam` 后交给 `dao.TEntityCount`）；`FetchEntityList` 确保 `OrderBy` 默认 `id ASC`（不影响写路径的 `entityFilterToParam` 调用方） |
| DAO | `storage/rdb/internal/dao/table_entities.go` | 新增 `TEntityCount`（仿 #337 `TAPIKeyCount`，复制 `whereParam` 清 `Limit/OrderBy`，`internal.Struct2Where`，`SELECT count(*)`，完整走 `stateful.SQLRecord` 计时、`defer record.Print` 与 `sql_access` 指标上报——与 `QueryList` 一致） |
| 不需要改 | `model/quota`、`model/rate_limit_policy`、`storage/rdb/route_rules`、`model/shared`、各 `db_ddl*.sql`、`stateful/container/rdb/components.go` | 批量 adapter 方法、DAO `,in` 字段、wiring 均已就绪，直接复用 |

### 5.2 需补 `CountEntityList` 方法的测试 fake（共 9 处类型）

逐一 grep 核实实现 `model/entity.EntityStorager` 的 fake 如下：

1. `model/entity/mocks_test.go`：`fakeEntityStorager`（`model/entity` 内 `EntityManager` 与 `EntityTypeManager` 单测共用这一个 fake 结构体）。
2. `model/imods/mocks_test.go`：`fakeEntityStorager`（`:287` 有 `var _ entity.EntityStorager` 断言）。
3. `model/quota/mocks_test.go`：`fakeEntityStorager`（`:84` 有断言；该包内部另有同名结构在不同 package 不受影响）。
4. `model/rate_limit_policy/mocks_test.go`：`fakeEntityStorager`（`:142` 有断言）。
5. `endpoints/openapi_v1/entity/delete_test.go`：`fakeDeleteEntityStorager`（其 `CountEntityList` 实现需按 `ParentID`/`EntityID`/`Type` 过滤底层切片计数，保证删除检查 409 测试仍按真实条件判断）。
6. `endpoints/openapi_v1/entity_type/delete_test.go`：`fakeDeleteRefEntityStorager`（同包 `entity_type/one_test.go` 复用该类型，只改 1 处定义；计数按 `Type` 过滤）。
7. `endpoints/innerapi_v1/ai_route/export_test.go`：`fakeEntityStoragerForAIRoute`（无 `var _` 断言、隐式实现，必补）。
8. `endpoints/innerapi_v1/mod_api_key/export_test.go`：`fakeEntityStoragerForRule`（同上）。
9. `endpoints/innerapi_v1/rate_limit_policy/export_test.go`：`fakeEntityStoragerForRateLimit`（同上）。

> `model/api_key/api_key_list_wiring_test.go:91` 的包装 fake 是**内嵌接口** `entity.EntityStorager`，内嵌接口会自动提升新方法满足编译，无需改动；Phase 5 跑全量 `go build ./...` 与 `go test ./...` 时编译器还会兜底捕获任何其余隐式实现者。

## 6. 性能预算对比

以 `N` = 匹配过滤条件的 Entity 总数（或全表 Entity 总数）、`P` = 当前页条数（分页模式 `P ≤ 100`）、`U` = 配额单位种类数（通常 1~2）：

| 场景 | 修复前 SQL 条数 | 修复后 SQL 条数 | 修复后 Redis / 内存 |
|---|---|---|---|
| 显式分页 `page=1&page_size=20`，N 大 | 分页 1 + 页内最多 3P 关联单查 + 全量 1 + 全量最多 **3N** 关联单查 = **最多 `2 + 3(N+P)` 条**（含全量 `3N` 单查） | **最多 5 条**（1 分页 SELECT + 最多 3 关联 `IN` + 1 `COUNT(*)`），与 `N` 无关 | 只构造 `P` 个 Entity 对象并只读它们的余额（`U` 次 MGET）；count 为纯 `COUNT(*)` 不碰 Redis |
| 无参全量 `GET /entities`（前端默认模式） | 1 条全量 SELECT + 最多 **3N** 条关联单查 + `U` 次 MGET | 1 条全量 SELECT + **最多 3 条关联 `IN`**（与 `N` 无关） | `U` 次 MGET 不变（前端确实消费全量行的 `balance`）；`ORDER BY id ASC` 稳定顺序 |
| 删除 Entity 子节点检查 / 删除类型引用检查 / 创建重名检查 | 各最多 `1 + 3N_sub` 条 SQL + 多余 MGET | **各 1 条 `COUNT(*)` SQL，0 次 Redis** | 无关联对象物化 |
| InnerAPI 导出 / `imods` 内部 `FetchEntityList` | 最多 `1 + 3N` 条 SQL | 1 条 SELECT + ≤3 条 `IN` | 返回的 `EntityParam` 内容保持一致（需集成回归验证导出一致） |

事务边界说明：批量 `IN` 预加载仍在 `FetchEntityList` 原有 `txn.AtomExecute` 内执行，保持当前页（或全量集）行与关联对象同事务快照的既有语义；`populateQuotaBalances` 仍在事务提交后执行，不占数据库连接等 Redis；`COUNT(*)` 为单条聚合语句单独执行（与 #337 一样接受 list 与 count 非同一快照的最终一致性）。

## 7. 风险与缓解

| 风险 | 说明 | 缓解 |
|---|---|---|
| `QuotaPlan` 指针共享覆盖余额 | 多个 Entity 共用同一 `QuotaPlanID`（较少见但理论合法，Entity 各自也可能挂不同配额），批量 map 直接赋同一指针会让后写 `Balance` 覆盖前者 | 回填时 `planCopy := *plan; planCopy.Balance = nil; one.QuotaPlan = &planCopy` 按值拷贝；专门单测覆盖两 Entity 共享 plan ID 但不同余额 |
| `nil` 与默认占位对象差异导致响应 JSON 变化 | 原单查对 `QuotaPlan`/`RateLimitPolicy` 未命中赋 `nil`，对 `RouteRules` 未命中保留默认对象；与 `api_key` 不同 | 严格按 §2.2 表实现，单测用 `json.Marshal` 将批量路径输出与逐条调用原 `populateAssociatedData` 的输出做逐字节/深度相等断言（覆盖全有/部分有/全无/外键悬空/外键为 nil 矩阵） |
| 空 ID 切片触发 gendry `in` 报错 | `struct2map` 对非 nil 空切片 `IsZero()` 为 false，批量 Param 若传空 slice 会触发 gendry `errEmptySliceCondition` | 收集 ID 时去重且只收非 nil（EntityID 不相关，这里都是 int64 外键 ID），`len(ids)==0` 直接跳过对应批量方法；批量 adapter 本身也已对 `len(ids)==0` 短路；分块大小固定 500 |
| `COUNT(*)` 参数非 nil 空 `EntityIDs` | `EntityFilter.EntityIDs` 为空切片时 `entityFilterToParam` 的 `hasCondition` 用 `len>0` 判断正确，但 `TEntityParam.EntityIDs` 若被赋值非 nil 空切片会传空 `in` | `CountEntityList` 清 `Page/PageSize` 后复用 `entityFilterToParam`：注意当 `EntityIDs` 为非 nil 空切片时函数虽然 `hasCondition` 为 false 但 `param` 仍会带上 `EntityIDs: filter.EntityIDs`（非 nil 空切片）——需在 `CountEntityList` 或 `entityFilterToParam` 中把 `EntityIDs` 仅在 `len>0` 时映射到 `param.EntityIDs`（顺手修掉这个潜在隐患并加单测，不影响正常调用） |
| 默认 `ORDER BY id ASC` 影响无参全量顺序 | 原来无显式 ORDER BY 一般也是 InnoDB 聚簇主键序 | 行为等价且更确定；Phase 9 跑 InnerAPI 导出/版本单调相关测试确认无快照差异回归 |
| 关联缺失时的既有行为对比（api_key vs entity） | Entity 原单查 `QuotaPlan` 未命中赋 `nil` 后 `omitempty` 在 JSON 中**省略** `quota_plan`（尽管 `entities.md` 字段表说非空，实际单查对悬空外键本就如此）；本次不改代码语义只保持完全一致 | 以现状代码行为为准写等价断言，不借性能优化夹带默认值行为变更；如未来要修悬空外键契约另立 issue |

## 8. 文档同步计划（后续 Phase 2/3/6 执行）

- **Phase 2（`api-define`）**：更新 `design-docs/api-define/OpenAPI接口定义/entities.md` §2.2——请求参数表与无参全量/clamp 规则**无需改动**；仅把 `list` 字段表中 `quota_plan` 的「不含balance字段」修正为「包含 `balance`（由服务端按 `unit` 分组批量读取实时余额填充）」（与实现及前端实际消费一致），`pagination.total` 描述不变（仍为过滤后总数）。InnerAPI 文档无字段变更。
- **Phase 3（`sys-design`）**：
  - 《模型层设计文档.md》：`EntityStorager` 方法清单与 `EntityManager.FetchEntityList` 说明更新为批量预加载 + 新增 `CountEntityList`；
  - 《存储层设计文档.md》：`EntityStorager` 方法清单、`TEntityCount` 特殊 DAO 说明（剥离 `Limit/OrderBy`）、`FetchEntityList` 默认 `OrderBy` 位置与 `CountEntityList` 复用 `entityFilterToParam` 约定；
  - 《接口层设计文档.md》Entity 列表/删除/类型删除相关条目：`total` 走 `COUNT(*)`、存在性检查禁止全量展开列表；
  - 《数据库设计文档.md》：表结构无变化，无需修改（或仅核对 `entities` 索引清单已准确）。不新增 `details/` 文档，`summary.md` 不变。
- **Phase 6（集成测试设计）**：更新 `test/integration/tests/entity/list/` 对应的 `test/integration/tests/entity/design.md` 以及 `test/integration/tests/entity_type/design.md`（已核实两个目录及各自 `design.md` 均存在），按 `ai-gateway-api-integration-test-design` skill 12 项清单设计分页 `total` 与无参全量一致性、批量预加载字段/余额一致、删除与重名引用冲突回归及独立实例 SQL 条数常数级锁用例。
- **Step 6（Phase 10）**：通用批量预加载/`COUNT(*)` 范式已沉淀在模型/存储层文档中，不单独新增 `details/` 文档。

## 9. 回滚方案

改动只涉及只读查询路径与 endpoint 内部存在性检查方式，无表结构、无索引、无导出字段、无写接口契约变更。回滚只需还原对应提交的 `list.go` / 三处引用检查 endpoint / `model/entity` / `storage/rdb/entity` 与 `TEntityCount` 相关提交即可；保留 `CountEntityList` 与 `TEntityCount` 在代码中亦不影响其他接口。

## 10. Phase 跟踪清单（`ai-gateway-api-rd-workflow`）

- [x] **Phase 0**：需求与范围界定——只做 `/entities` 查询链路与直接存在性检查的性能优化（`COUNT(*)` + 批量预加载 + 默认稳定排序）；不改前端、不改无参全量与 clamp 契约、不加新 Query 参数、不改表结构/索引、不改 InnerAPI 导出格式；`/entity-types` 代码不在本次范围。非平凡改动（多文件、接口加方法波及 9 处 fake）。
- [x] **Phase 1**：已创建本目录 `design-docs/modifications/2026-12-29-entity-list-performance/` 下 `change-summary.md`、`api-changes.md`、`design-changes.md` 三份文档。
- [x] **Phase 2**：已更新 `design-docs/api-define/OpenAPI接口定义/entities.md` 与 `00-common.md`（纯文档对齐既有代码与已有集成测试行为，代码零改动）：核查发现 `entities.md` 中不止 §2.2 列表，§2.1 创建、§2.3 详情、§2.4 全量更新、§2.5 部分更新共 5 处返回说明都误写「不含 balance / 不返回 balance」（实际这些接口均调 `FetchEntity` → `populateQuotaBalance` 返回 `balance`，且 `create_test.go:176`、`full_update_test.go:234`、`partial_update_test.go:154` 已断言 `balance` 存在）。已统一把这 5 处返回说明更正为包含实时 `balance`（含无限配额 sentinel `used=0, remaining=100000000`），同步给 §1/§2.1/§2.2 的 `quota_plan` JSON 示例补上 `balance`；在 §2.2 补充「过滤作用于服务端全表、无参仍返回全部、`total` 由 `COUNT(*)` 统计、空集合 `list=[]`」说明；将 `00-common.md` 的 `QuotaPlan` 标题「（不含 balance）」修正（其正文本就已写明 `balance` 为只读返回字段），`balance` 字段定义本身不变。请求侧 `quota_plan` 输入无需传 `balance` 的说明保持不变。
- [x] **Phase 3**：已更新 `design-docs/sys-design/` 下四份文档：《模型层设计文档》（§4.10.2 `EntityParam` JSON tag 与 `EntityFilter.EntityIDs` 对齐代码、补 `EntityStorager` 接口含 `CountEntityList`、补批量预加载与计数语义说明块）、《存储层设计文档》（§2.4 `TEntityCount` 与 `EntityIDs` 空切片防御、§3.3.1 `entity/entity.go` 方法清单与 `CountEntityList`/默认排序/批量预加载落点说明）、《接口层设计文档》（§4.2.3 `GET /entities` 列表查询约束 blockquote 与路由表说明、§4.2.2 类型删除 409 说明、§4.4.6 `total` 统计补充 `/entities` `CountEntityList`）、《数据库设计文档》（§6.4 `id` 主键行说明补列表默认排序及「本次无表结构/索引变更」说明）。**方案修正记录**：Phase 3 核对源码时发现 `entities` 表自增主键列名是 **`id`**（`TEntity.ID \`db:"id"\``，`PRIMARY KEY (id)`），而非 `api_keys` 表的 `inner_id`，已将本目录三份方案文档及全部 `sys-design` 引用中的默认排序统一更正为 **`ORDER BY id ASC`**（并注明两表主键列名差异，避免实施误写 `ORDER BY inner_id ASC` 报 `no such column`）；`entities.md` 与 `00-common.md` 未写死 `inner_id` 无需改。未新增 `details/` 文档，`summary.md` 不变。
- [x] **Phase 4**：已完成代码实现（未改前端代码、未改表结构/索引、未执行任何 git 提交）：DAO `table_entities.go` 新增 `TEntityCount`（剥离 `Limit`/`OrderBy`/空 `EntityIDs`、完整 `SQLRecord` 计时与 `sql_access` 指标上报）；Storage `entity.go` 实现 `CountEntityList`（复用 `entityFilterToParam` 清分页）、`entityFilterToParam` 仅在 `len(EntityIDs)>0` 时写 `EntityIDs`、`FetchEntityList` 路径补默认 `OrderBy = "id ASC"`（不动 `UpdateEntity`/`DeleteEntity`）；Model `entity.go` 接口加 `CountEntityList`、`entity_manager.go` 新增 `CountEntityList` 透传与 `FetchEntityList` 接入批量预加载（新增 `entity_list_batch.go` 含 3 个窄批量接口、`populateAssociatedDataBatch`、500 分块、按类型回退原单查、`QuotaPlan` 值拷贝隔离及 Entity 特有 `nil`/默认占位规则；`populateAssociatedData` 单查原函数与 `FetchEntity` 详情路径完全未改）；四处 endpoint（`entity/list.go` 显式分页 `total`、`entity/delete.go` 子节点、`entity_type/delete.go` 引用、`entity/create.go` 同名）改调 `CountEntityList`（无参路径未改）。9 处测试 fake 均已补 `CountEntityList`（删除/类型删除 fake 按对应条件计数，其余回调 fake 复用 `listFn` 计数且不污染 `listed` 记录）。验证：`gofmt`、`go build ./...`、`go vet`、受影响 **11 个包既有单测全部 PASS**（`model/entity`、`imods`、`quota`、`rate_limit_policy`、`storage/rdb/entity`、`dao`、4 个相关 endpoint 包与 3 个 InnerAPI 包）；另跑全仓测试二进制编译检查 `go test -run '^$' ./...` **exit=0**（确认 9 处 fake 之外无遗漏实现者），`test/integration` 的 `entity`/`entity_type`/`api_key` 包 `go vet` 通过。新增专项单测在 Phase 5 补充。
- [x] **Phase 5**：已补充单元测试（仅 `ai-gateway-api` 代码，无前端/git 变更），验证全部通过：
  - 新增 `model/entity/entity_list_batch_test.go`（内部包 `entity`）：`TestEntityListBatchMatchesSingleJSONAndZeroSingleQueries`（覆盖外键全有/部分 nil/悬空外键查不到/共享 plan/全 nil 矩阵，批量路径与单查 `populateAssociatedData` 输出 `json.Marshal` **逐字节相等**，断言 3 类单查 0 调用、批量各 1 次且 ID 去重为精确 3 个，并显式断言 `QuotaPlan` 未命中为 nil 而 `RouteRules` 保留默认对象）、`TestEntityListBatchUniqueIDsAndEmptyList`（空列表零批量查询 + ID 集合唯一性）、`TestEntityListBatchSharedQuotaPlanBalanceIsolation`（两 Entity 共享 `QuotaPlanID` 指针隔离与 `Balance` 80/30 不互覆）、`TestEntityListBatchChunkingErrorsAndFallback`（1200 个 ID 分 3 块 500、配额/限流/路由三类批量 error fail-fast、Redis 余额 error 仅降级返回主数据、非批量 mock 回退路径与单查 JSON 相等）、`TestEntityCountEntityListManager`（Manager 透传 Count 不碰缓存、错误透传）。
  - 新增 `model/entity/entity_list_wiring_test.go`（外部包 `entity_test`，避免内部测试包引用 `model/quota` 的 import cycle）：断言生产 `quota`/`rate_limit_policy` adapter 与 `route_rules.RouteRulesStorager` 类型满足窄批量接口。
  - 新增 `storage/rdb/entity/entity_count_test.go`（SQLite 实库）：`CountEntityList` 忽略分页匹配 `type`/`parent_id`/`EntityIDs` 组合过滤、`name` 精确（子串 0 命中）、nil filter 全表计数、空切片不触发 `in` 错误、`entityFilterToParam` 不污染写参数、`FetchEntityList` 默认 `ORDER BY id ASC`、DAO `TEntityCount` 直接调用剥离 `Limit`/`OrderBy` 且 `sql_access` 指标精确 +1。
  - 新增 endpoint 单测：`endpoints/openapi_v1/entity/list_count_test.go`（`list_count_test` 覆盖显式分页用 Count 结果 57 而非 list 长度、无参不发 Count 且 `page_size=total`、空列表 JSON `[]` 非 null、分页 clamp `page=0/page_size=500` 与 `type/parent_id` 空串忽略；以及 `EntityCreateAction` 同名走 Count 不走 List 与 Count error 原样透传）、`endpoints/openapi_v1/entity/delete_count_test.go`（子节点冲突 409 未调 List 与未删数据）、`endpoints/openapi_v1/entity_type/delete_count_test.go`（类型引用 409 与删除成功分支 `fetchListCalls` 均为 0，确认走 Count 而非 Fetch）。`entity/delete_test.go` fake 仅加 `listCalls` 计数器用于断言。
  - 环境无 `make`，按 Makefile 等价 `go test` 执行（直接取 `go test` 退出码）：`./model/... ./lib/... ./endpoints/...` **exit=0**；全仓 `go test -count=1 -timeout 300s -p 1 ./...` **exit=0、0 FAIL**（含 `storage/...` 全部包）；`model/` 语句覆盖率 **86.1% ≥ 70%**（高于 Phase 5 前的 85.6%）。临时覆盖率文件与日志已清理。
- [x] **Phase 6**：已完成集成测试设计文档（先设计后代码，本 Phase 未写测试代码）：
  - **`test/integration/tests/entity/design.md`**：§1 概述更正滞后的「返回不含 `balance`」表述为创建/列表/详情/更新均含 `balance`，补充无参全量契约、本次性能优化（`COUNT(*)` + 批量预加载 + `id ASC` 默认排序）与三处存在性检查改 Count 说明；§2 `E-2` 描述更新；§3 统计同步（列表 `3→12` 补登既有漏登的 `E-2-004`~`008` + 新增 `E-2-009`~`012`，删除 `4→5` 新增 `E-6-005`，合计 `58→68`，注明其余行沿用原口径）；§5 目录补 `perf_count_test.go`；§7.1~7.2 对齐无参全量/clamp/精确 `name` 参数说明与含 `balance` 的返回字段表（补 `description`/`route_rules`）；§7.3 总览与 §7.4 详细设计补登 `E-2-004`~`008` 并新增 `E-2-009`（跨页 `total` 一致与组合过滤、精确 `name` vs 子串）、`E-2-010`（关联批量预加载与实时 `balance` 与详情一致、内部外键字段不外泄）、`E-2-011`（无参/空串 `page=&page_size=` 全量与 `page=2&page_size=` 显式分页边界契约）、`E-2-012`（独立实例 `sql_access` SQL 常数锁：分页仅 1 列表 SELECT + 1 COUNT + 各 1 `IN`、单查模板增量 0、`page_size=1` 与 `20` 增量相等，无参全量不发 COUNT，零墙钟断言）；并将 `E-2-001` 过时的设计断言「`balance` 不存在」更正为「存在 IsObject」（Phase 7 在测试代码同步补存在性断言，删除固化旧描述的文档表述，符合 skill 家族 12）。§11 补 `E-6-005` 详细设计（他人有子节点不阻挡本 Entity 删除证明 `ParentID` count 归因准确，有子 409/有挂载 409 每次回读零变更）。
  - **`test/integration/tests/entity_type/design.md`**：§1 说明类型删除引用检查改 `CountEntityList` 外部不变；§3 统计 `删除` `2→4`、合计 `23→25`（补登既有 `ET-5-003` + 新增 `ET-5-004`）；§10.3 总览与 §10.4 详细设计补登 `ET-5-003`（422）并新增 `ET-5-004`（其他类型被引用不影响本类型删除、本类型两次 409 拒绝后类型与 Entity 回读均不变）。
  - **skill 12 项清单与 10 条反面模式自检结论**：全部集合一致性断言指定 `ElementsMatch` 不用 `Contains` 代表全集；所有拒绝场景（409/422/重名冲突由既有 `E-1-006` 回归覆盖）带或重申回读零变更（`E-6-005`/`ET-5-004` 明确每次 4xx 后 GET 回读逐字段不变）；写路径（本次未改写校验仅改重名检查查询方式）`name` 精确语义由正/反用例锁定（`E-2-009`）防误改模糊；无 InnerAPI 导出字段变更（`imods` 内部 `FetchEntityList` 结果一致由既有导出集成回归验证，Phase 9 跑相关 innerapi 包）；无 PATCH/PUT 字段变更（既有 `E-4`/`E-5` 包在 Phase 9 回归）；无新增 MySQL 并发写缺陷场景（跑既有 MySQL 集成回归）；性能锁一律用 SQL 计数指标不写墙钟阈值。测试 fixture 隔离沿用各测试函数自建独立 `type`（或独立实例），不破坏 `TestEntity_List` 既有 8 个子用例的全局 `total` 基线断言（新增 `E-2-009`~`012` 放新独立测试函数）。
- [x] **Phase 7**：已完成集成测试代码实现与双后端运行验证（未改前端、未做 git 提交）：
  - **代码改动（集成测试）**：`entity/list/list_test.go` 的 `E-2-001` 按更正后的设计补 `quota_plan.balance` 对象存在性断言；新增 `entity/list/list_count_test.go`（`TestEntityListCountAndBatch` 含 `E-2-009`/`E-2-010`/`E-2-011`）、`entity/list/perf_count_test.go`（`TestEntityListSQLPerfCounts` 含 `E-2-012` 独立实例 `sql_access` SQL 计数锁，新增本地指标解析器无跨包复用冲突）、`entity/delete/count_regression_test.go`（`TestEntity_DeleteCountRegression` 含 `E-6-005`）、`entity_type/delete/count_regression_test.go`（`TestEntityType_DeleteCountRegression` 含 `ET-5-004`）、`entity_type/list/empty_page_test.go`（`TestEntityType_ListEmptyPaginationParams` 含 `ET-2-007`）。
  - **测试抓出并已修复的 1 个真实代码缺陷**：新增的 `E-2-011` 空串分页参数用例首轮运行发现 `?page=&page_size=` 返回 `total=0` 空列表——根因是 `entity/list.go` 和 `entity_type/list.go` 在 `OptionalPagination` 返回 `paginated=false` 时漏清空 `filter.Page`/`filter.PageSize`（`BindForm` 把空串绑定为非 nil `*int(0)`），storage 拼出 `LIMIT 0,0` 违反合同。已按合同修复两处 `else { filter.Page = nil; filter.PageSize = nil }`（全局仅这两个 `OptionalPagination` 调用方），并在 `entity` 单测补了该分支断言、新增 `ET-2-007` 集成回归、同步更新 `entities.md`/`entity-types.md` 对齐的 `api-changes.md`/`design.md` 和 `接口层设计文档.md`。方案范围已同步记录该同族最小修复（Phase 0 范围微调注记）。另 `E-2-009` 首轮测试期望曾误用 `strings.Contains` 算子串，已改为按精确 `name` 合同断言子串 0 命中。
  - **验证结果（已先重建 `ai-gateway-api.exe`，直接取 `go test` 退出码）**：修改后的 `entity`/`entity_type` endpoint 单测 PASS；`go vet` 相关集成测试包通过；**SQLite 后端** `./tests/entity/...`（10 包）+ `./tests/entity_type/...`（5 包）全模块 **15 包全 `ok`（exit=0）**，其中 `TestEntityListSQLPerfCounts` 单独 `-count=3` **PASS exit=0**（实测每次显式分页恰好 1 条分页 SELECT + 1 条 COUNT(*) + 3 类关联各 1 条 IN、0 条单查，无参全量 0 条 COUNT，且 `page_size=1` 与 `20` 增量完全一致）；**MySQL 后端**（`127.0.0.1:3307`）同组 **15 包全 `ok`（exit=0）**，新列表与性能用例在 MySQL 下 `-count=3` **PASS exit=0**；MySQL `ai_gateway_it_%` 临时库查询 **0 残留**。临时日志已清理。响应字段与 schema 未变，schema 测试在 Phase 8 统一执行。
- [x] **Phase 8**：已完成 schema 核对与 schema 测试（响应字段本身未变，仅更正集成测试 schema 中滞后的 `quota_plan` 描述，未改产品代码）：
  - **核对结论**：`test/integration/tests/schema/openapi/entity.go` 中 `EntitySchema.Fields["quota_plan"].Nested` 原指向 `QuotaPlanWithoutBalanceSchema`（注释「不含 balance」），而 `EntitySchema`/`EntityListItemSchema` 的全部 5 个消费点（`openapi_schema_test.go` 的创建、列表、详情、PUT、PATCH）对应接口均返回含 `balance` 的 `quota_plan`（与 `api_key.go` 中含 balance 列表项使用 `QuotaPlanWithBalanceSchema` 一致）。原 schema 因 `validateObject` 只校验已声明字段而漏检了 `balance`。
  - **改动**：仅将 `entity.go` 的 `quota_plan` 嵌套 schema 改为已有的 `QuotaPlanWithBalanceSchema` 并更新两处注释为「`quota_plan` 含 balance」；未改动 `QuotaPlanWithoutBalanceSchema` 本体（避免影响其他引用方），`EntitySchema` 顶层 `Required`/`Optional` 字段集合不变。
  - **验证结果**（已先 `go build -o ai-gateway-api.exe .` 重建二进制，exit=0）：SQLite 后端（`AIAPI_FORCE_SQLITE=1`）`./tests/schema/...`（含 `openapi`、`innerapi`、`report` 三包）全部 `ok`（exit=0）；MySQL 后端（`AIAPI_MYSQL_DSN=root@tcp(127.0.0.1:3307)/`）`./tests/schema/openapi/... ./tests/schema/innerapi/...` 全部 `ok`（exit=0）。临时日志已清理。
- [x] **Phase 9**：已完成回归验证（全部先重建 `ai-gateway-api.exe` exit=0，直接取 `go test` 退出码，未做 git 提交）：
  - **单元回归与覆盖率门禁**：`go test -count=1 -timeout 300s ./model/... ./lib/... ./endpoints/... ./storage/...` **exit=0**；`model/` 语句覆盖率 **86.1% ≥ 70%**（exit=0）；全仓串行 `go test -count=1 -timeout 300s -p 1 ./...` **exit=0（0 FAIL）**。临时覆盖率文件与日志均已清理。
  - **SQLite 集成回归**（`AIAPI_FORCE_SQLITE=1`，`-p 1`）：`./tests/entity/... ./tests/entity_type/... ./tests/api_key/... ./tests/innerapi/mod_api_key/... ./tests/innerapi/ai_route/... ./tests/innerapi/epp_data/... ./tests/quota_period_reset/... ./tests/export_encryption/... ./tests/auth/readonly_admin/...` 共 **31 个包全部 `ok`（exit=0，0 FAIL）**，覆盖 Entity/EntityType 全模块、API-Key 挂载与 InnerAPI 导出、AI 路由导出（Entity 路由规则导出）、EPP 数据导出、配额周期重置、导出加密与只读管理员权限链路。
  - **MySQL 集成回归**（`AIAPI_MYSQL_DSN=root@tcp(127.0.0.1:3307)/`，`-p 1`）：`./tests/entity/... ./tests/entity_type/... ./tests/api_key/... ./tests/innerapi/mod_api_key/... ./tests/innerapi/ai_route/...` 共 **27 个包全部 `ok`（exit=0，0 FAIL）**；事后查询 `information_schema` 中 `ai_gateway_it_%` 临时库数量为 **0**。
  - **格式与前端隔离核查**：全部改动/新增 Go 文件经 `gofmt -l` 检查并修正格式通过；`ai-gateway-web` `git status` 干净（0 改动）。
- [x] **Phase 10**：已完成收尾与总结（补充实施记录、清理临时文件；未自动执行 git commit/push）。
