# Issue #338 变更摘要：`/configs/ai-route` 导出 N+1 查询导致跨机房 conf-agent 超时

> 上游 Issue：[rainway-ai-gateway/ai-gateway-api#338](https://github.com/rainway-ai-gateway/ai-gateway-api/issues/338)
>
> 状态：已按 `ai-gateway-api-rd-workflow` skill 完成 Phase 0–10 全流程（分阶段确认执行完毕）。代码、单元/集成/schema 测试及设计文档已同步；未执行 `git commit` / `git push`。

## 1. 背景与现象

`GET /inner-api/v1/configs/ai-route` 每次请求在 `ExportConfig` 的同一个数据库事务内串行执行大量 SQL。远端机房 gateway-api pod 到 MySQL 的 RTT 为 20–100 ms 量级，串行查询把网络往返延迟放大为秒级端到端耗时：

| 机房 | 实测耗时（issue 数据） | 结果（conf-agent `ConfTaskTimeoutMs = 1500`） |
|------|----------------------|----------------------------------------------|
| a（近 MySQL） | 0.3 s | 成功 |
| b | 2.2 s | 超时 |
| c | 6.3 s | 超时 |
| d | 8.3 s | 超时 |
| e | 10.8 s | 超时 |

`ConfTaskTimeoutMs = 1500` 在 `conf-agent/conf/conf-agent.toml:22` 得到确认。线上 5 机房中仅近 MySQL 机房的 pod 能稳定响应，conf-agent 重试后集中在少数 pod，造成流量倾斜和单点压力。配置无变更时（conf-agent 每 5 s 轮询携带当前版本），生成器仍被完整执行，多秒事务持续占用数据库连接。

## 2. 源码核实结论

以下结论均基于当前分支（`v0.3.0-dev`）源码直读核实，与 issue 根因判断一致，并补齐了 issue 未展开的实现细节：

| # | 位置 | 核实事实 |
|---|------|----------|
| 1 | `model/imods/ai_route_exporter.go:167-176`、`:180-198` | Key 级和 Entity 祖先链循环内分别调用 `FetchRouteRulesByID`（`:168`、`:187`），单次执行 `WHERE id = ?` 点查（`storage/rdb/route_rules/route_rules.go:109-124`）。记这两处循环实际发起的 ByID 查询总数为 `M`（同一规则被多个 Key/Entity 引用时会重复查，不去重），`M` 随 Key 数与 Entity 层级深度增长。 |
| 2 | `model/imods/ai_route_exporter.go:134`、`:139` | `FetchAPIKeyList` / `FetchEntityList` 在生产装配（`stateful/container/rdb/components.go:413-418`）中注入的是 RDB storager 直连实现（`storage/rdb/api_key/api_key.go:128-150`、`storage/rdb/entity/entity.go:72-90`），空 filter 无分页 LIMIT，各执行 **1 条 SELECT**，不走 `APIKeyManager.populateAssociatedData`，不存在额外的 Key 关联查询。 |
| 3 | `model/imods/ai_route_exporter.go:151`、`:215`；`model/iversion_control/version_control.go:104`；`storage/rdb/version_control/version_control.go:53-60` | 固定查询除 `api_keys`、`entities` 外还有：Global 规则 `FetchRouteRules`（1 条 SELECT）、`targetAffinityManager.Get`（1 条 SELECT，`storage/rdb/target_affinity/target_affinity.go:43-61`）、`UpsertConfigLastExportedVersion` 内部 `latestConfigVersion`（1 条 SELECT；未变更时直接返回旧版本，**不写库**）。因此未变更轮询的 SQL 精确为 **`5 + M` 条 SELECT**（`M ≈ 166` 时约 171 条），外加事务 BEGIN/COMMIT 往返；变更时另加 1 条 `config_versions` INSERT（MySQL 下还有 savepoint/release 往返）。 |
| 4 | `model/shared/types.go:251-261`；`model/imods/ai_route_exporter.go:90`；`stateful/container/components.go:113` | `FetchAllRouteRules` **已在 `shared.RouteRulesStorager` 接口中**（`types.go:260`），导出器字段类型即为该接口，调用它无需改任何接口或 mock 方法签名。 |
| 5 | `storage/rdb/route_rules/route_rules.go:109-124`、`:148-167`、`:264-277` | `FetchAllRouteRules` 用空条件 `dao.TRouteRulesList`（`table_route_rules.go:52-62`，无默认 LIMIT）执行 **1 条全表 SELECT**；与 `FetchRouteRulesByID` 一样逐项调用 `routeRulesDataToParam`，且该函数显式填充了 `param.ID`（`:266`）及 `Enabled`/`Rules`。因此用返回项的 `*rr.ID` 建 map，值与原单查返回值结构完全等价。 |
| 6 | `storage/rdb/route_rules/route_rules.go:119-121`；`model/imods/ai_route_exporter.go:172`、`:191` | `FetchRouteRulesByID` 在 ID 不存在时返回 **`(nil, nil)`，不返回错误**；现有生成器对 `routeRulesParam == nil` 是静默跳过。因此 map 未命中（`routeRulesByID[id]` 得 `nil`）必须同样静默跳过，**不能改成报错**。 |
| 7 | `model/shared/types.go:172-176`；`storage/rdb/route_rules/route_rules.go:264-277`；`storage/rdb/route_rules/route_rules.go:59-78` | `RouteRulesParam` 只有 `ID`/`Enabled`/`Rules`，**不含 `Type`/`Owner`**，`routeRulesDataToParam` 也不填这两个字段；且 `FetchRouteRules` 内部用 `dao.TRouteRulesOne`（`WHERE type=? AND owner=?`）走 `uk_type_owner`（`db_ddl.sql:610`）。所以**不能用 `FetchAllRouteRules` 的结果安全地推导 Global 规则**，应保留现有 1 次 `FetchRouteRules(global)` 点查（详见 §4）。 |
| 8 | `storage/rdb/route_rules/route_rules.go:126-146` | 仓内虽已有 `FetchRouteRulesByIDs(ids)`（`WHERE id IN (...)`，返回 map，#337 引入），但它是 `storage/rdb/route_rules.RouteRulesStorager` 具体类型的方法，**未加入 `shared.RouteRulesStorager`**。若把它加进公共接口会波及全部 8 处以上手写 fake。 |
| 9 | `model/iversion_control/version_control.go:86-117`；`storage/rdb/txn/txn.go:36-43`；`lib/xdb.go:130-141`；`stateful/config_database.go:149-153` | `ExportConfig` 经 `itxn.ExecuteWithRetry` → `txn.AtomExecute` 开事务，`RDBTxnExecute` 把事务上下文 `dc`（`*lib.DBContext`）传给 generator；各 storager 的 `NewBFEDBContext` 识别该 ctx 并复用同一个事务对象。只要 generator 继续用传入的 `ctx` 调 `FetchAllRouteRules`，新增查询自动处于同一事务快照内。 |
| 10 | `model/iversion_control/version_control.go:90-104`；`model/imods/ai_route_exporter.go:125` | 版本签名是对 `DataWithoutVersion` 序列化后的 MD5，必须先有生成结果才能算签名；`lastVersion` 判等也发生在 `ExportConfig` 返回之后。这解释了“配置没变仍跑 generator”的原因；消除 N+1 后固定查询数已足够小，无需为此改动共享版本控制框架（§6）。 |

## 3. 目标与范围

### 3.1 目标

1. 消除 `AIRouteGenerator` 中 Key/Entity 层级两处 `FetchRouteRulesByID` 的 N+1 查询，使其与 API Key 数量 `K`、Entity 数量 `E`、层级深度及引用重复度解耦。
2. 未变更轮询的 generator + 版本检查 SQL 固定为 **6 条 SELECT**（变更时 6 SELECT + 1 INSERT），把远端机房端到端耗时压到 conf-agent 1500 ms 超时以内。
3. 导出内容（`RouteRules`、`ApikeyRouteTableBindings`、`TargetAffinity`、`Version` 语义、绑定顺序）与现有行为完全一致；所有读取保持在原事务快照内。
4. 不修改数据库 DDL/索引、不修改 OpenAPI/InnerAPI 请求响应契约、不修改 `shared.RouteRulesStorager` 接口签名。

### 3.2 改动范围

| 类别 | 文件 | 说明 |
|------|------|------|
| 业务代码（唯一生产代码改动） | `model/imods/ai_route_exporter.go` | `AIRouteGenerator` 中预加载一次 `FetchAllRouteRules` 建 `map[int64]*shared.RouteRulesParam`，两处 `FetchRouteRulesByID` 改为 map 查找 |
| 单元测试 | `model/imods/ai_route_exporter_test.go`（必要时微调 `mocks_test.go`，预计不需要） | 现有依赖 `fetchByIDFn` 的用例改喂 `allFn`；新增零单查、重复引用、悬空 ID、批量查询报错等用例 |
| 存储层等价性测试（建议） | `storage/rdb/route_rules/route_rules_all_test.go` | 补一个 SQLite 测试验证 `FetchAllRouteRules` 返回项的 `ID` 与字段和 `FetchRouteRulesByID` 一致（生产存储代码不改） |
| 系统设计文档（实施阶段同步） | `design-docs/sys-design/details/InnerAPI配置导出与版本控制.md`（§4.9、§8）、`design-docs/sys-design/details/路由规则管理.md`（§7） | 更新导出读取步骤和性能说明，见 `design-changes.md` §8 |

`api-define/InnerAPI接口定义/ai-route.md` 无需变更：接口路径、参数、响应 JSON 字段、错误码均未新增或改变。按 `ai-gateway-api-rd-workflow` Phase 1 要求，目录内附 `api-changes.md` 明确记录“无接口契约变更”的核对结论。

## 4. Issue 四个待评估项的结论

| Issue 待评估项 | 结论 |
|----------------|------|
| 全局 `FetchRouteRules` 能否与批量结果复用 | **不合并，保留单独 1 次 `FetchRouteRules(global, "global")`。** `RouteRulesParam` 无 `Type`/`Owner` 且 `routeRulesDataToParam` 不填充它们，无法从 `FetchAllRouteRules` 结果中区分 `type=global, owner=global` 与同名 owner 的其他类型行，也无法对齐 `FetchRouteRules` 按 `(type, owner)` 精确过滤的语义。硬要复用需给 DTO 增加内部字段或改 DAO 返回类型，收益仅是省 1 条走 `uk_type_owner` 主键级点查（约 1 个 RTT），不值得扩大改动。保留它后 SQL 仍是 O(1) 常数。 |
| `route_rules` 规模与全量加载内存是否可接受 | **可接受，直接采用全量加载。** 表有 `UNIQUE KEY uk_type_owner(type, owner)`（`db_ddl.sql:610`），产品代码只在创建/更新 API-Key（`model/api_key/api_key.go:872,989`）、Entity（`model/entity/entity_manager.go:143,377`）或 Global（固定 `owner="global"`）时写入；`/route-tables` 端点仅有 GET 列表（`endpoints/openapi_v1/route_tables/endpoints.go:26-35`），不能任意创建游离行；删除 API-Key/Entity 会级联 `DeleteRouteRules`（`api_key.go:740-742`、`entity_manager.go:489-491`）。故行数上界约为 `1 + 有规则的 Key 数 + 有规则的 Entity 数`（≤ `1 + K + E`），而导出器本来就已把全部 `K` 个 API-Key 和 `E` 个 Entity 加载进内存，且返回的规则正文最终大部分也要放进导出 map。`routeRulesByID` 只额外持有指针，不做深拷贝。若未来允许脱离 Key/Entity 的独立大规模路由表，再退化为 `IN (...)` 批量查询。 |
| 是否保持在原事务内读取保证快照一致 | **是。** 不移动 `ExportConfig` 事务边界、不开新事务、不加缓存；`FetchAllRouteRules(ctx)` 使用 generator 收到的同一个事务 `ctx`，经 `dbCtxFactory(ctx)` 复用当前 `*sql.Tx`，与 `api_keys`/`entities`/Global 规则读取同一快照。 |
| `RouteRulesID` 指向记录不存在时的语义对齐 | **map miss 返回 `nil`，与 `FetchRouteRulesByID` 返回 `(nil, nil)` 完全对齐：静默跳过该级规则，不报错。** 仅批量查询本身失败时返回包装错误 `fetch all route rules error: ...` 并中断导出、回滚事务（与原 ByID 查询失败中断导出一致）。 |

## 5. 最终方案概览与收益

在 `AIRouteGenerator` 现有 Global 规则查询之后、遍历 `apiKeys` 之前插入一次 `FetchAllRouteRules(ctx)` 并构建以 `*ID` 为键的 map（构建时防御 `rr == nil || rr.ID == nil`）；循环内将两处 `e.routeRulesStorager.FetchRouteRulesByID(ctx, *...RouteRulesID)` 替换为 `routeRulesByID[*...RouteRulesID]`，其余判断（`Enabled != nil && *Enabled`、Key 非空、Entity 祖先回溯与缺失 break、`tableKey` 命名、绑定追加顺序、`TargetAffinity` 与版本回填）逐行保持不变。完整代码片段见 `design-changes.md` §3。

| 指标 | 修复前 | 修复后 |
|------|--------|--------|
| 配置未变轮询 SQL | `5 + M` 条 SELECT（`M` 随 Key/引用数增长，线上约 166，总约 171） | **固定 6 条 SELECT**（api_keys、entities、global route_rules、all route_rules、target_affinity、config_versions latest） |
| 配置变更导出 SQL | 上述 + 1 INSERT（及冲突重试/savepoint） | 6 SELECT + 1 INSERT（及原有 savepoint 机制） |
| 业务网络往返量级 | `O(K + 祖先链引用数)` 次串行网络往返（参数化单查还含 PREPARE+EXECUTE 双往返，本基准实测约 330 次往返） | **O(1)**：固定 6 条 SELECT、实测约 11 次协议往返；本机 RTT 注入实测 100 ms RTT 下约 **1.12 s**、25 ms RTT 下约 **0.29 s**（修复前分别约 33.4 s / 8.7 s，见 §10） |
| 数据库连接占用 | 多秒长事务占住 1 个连接 | 毫秒级至亚秒级事务，占用时长与远端 RTT 乘积同阶下降 |
| 接口/DDL/数据契约 | — | 零变更，回滚只需还原单文件 |

## 6. 备选方案与取舍

1. **方案 A（采纳）：`FetchAllRouteRules` + 内存 map。** 接口现成、单条 SQL、只改 `ai_route_exporter.go`；map 值与原 `routeRulesDataToParam` 产物同源。缺点是会读入未被当前 Key 祖先链引用的少量 Entity 规则行，行数上界仍受 `1+K+E` 约束，可忽略。
2. **方案 B（备选，暂不采用）：收集引用 ID 后调窄接口 `FetchRouteRulesByIDs`（`WHERE id IN (...)`，按 500 分块）。** 可参考 `model/api_key/api_key.go:152,448-465` 的类型断言模式而不破坏公共接口。缺点是需要先预遍历所有 Key 和 Entity 祖先链收集并去重 ID、处理空集与 `IN` 分块、决定未实现窄接口 fake 的回退策略，代码与测试分支明显更多；常规规模下同样只省 1 次 RTT（与方案 A 同为 1 次批量查询），收益不成比例。若未来 `route_rules` 出现大量不被引用的历史/游离大规则行，可平滑切换到此方案。
3. **方案 C（不在本次做）：在 generator 前按 `lastVersion` 短路或加缓存。** 提前查 `config_versions` 短路需要给 `VersionControlManager` 新增跨包方法，改动共享导出框架；TTL/进程内缓存则会引入多 pod 不一致与配置生效延迟。方案 A 已将未变更轮询降到固定 6 条轻量查询，无需承担这些复杂度。
4. **并发执行查询（不采用）：** `sql.Tx` 单连接本身串行处理语句，goroutine 并发查询同一事务不会减少往返等待，反而增加复杂度，保持串行 6 条查询即可。

## 7. 风险与回滚

- **行为回归风险：低。** 批量结果与单查走同一个 `routeRulesDataToParam`，map 查找覆盖的正是同一主键 `id`；主要回归点是测试 fixture 原来只配了 `fetchByIDFn`、且返回参数未设置 `ID`，实施时必须同步改为带 `ID` 的 `allFn`（详见 `design-changes.md` §7）。
- **瞬态锁重试兼容：** `ExportConfig` 外层 `itxn.ExecuteWithRetry` 在死锁/锁超时（1213/1205）时会整闭包重跑；本次只在闭包内新增纯读取与局部 map 构建，幂等且无副作用，天然兼容。
- **回滚：** 无 DB 迁移、无接口变更，直接回滚 `ai_route_exporter.go` 提交即可恢复原逻辑。

## 8. 数据面影响与兼容性说明

- **BFE 消费格式（`ai_route.data` / `AiRouteDataExport`）**：零变更。顶层 `Version`、`TargetAffinity`、`RouteRules`、`ApikeyRouteTableBindings` 及路由表内 `type`/`owner`/`rules`（含 `Cond`/`targets`/`fallbacks`）字段名、类型、默认值、必填性与导出规则全部不变；BFE `mod_ai_route` 无需任何改动或升级。
- **路由匹配语义**：表 key（`apikey_<key>`、`entity_<name>`、`global_default`）、`ApikeyRouteTableBindings` 的查找顺序（Key 级 → 直接挂载 Entity → 自底向上祖先 Entity → Global）、`enabled` 过滤与 `TargetAffinity` 恒导出默认值行为完全不变。
- **版本流与签名兼容性**：版本生成仍走 `VersionControlManager.ExportConfig`（MD5 签名、`config_versions` 单调递增版本、未变化返回旧版本、`lastVersion` 相同时 `Data` 返回 `null`）。同一数据库内容下，map 查找得到的规则正文与原单查相同，序列化字节与 MD5 签名不变，因此**部署修复本身不会造成额外的版本跳变或全量热加载**（配置无变更时仍返回原版本）。
- **OpenAPI / InnerAPI / DB 兼容性**：OpenAPI 无任何变更；InnerAPI 仅后端查询实现批量化，请求参数（`version`）、鉴权（`FeatureRoute + ActionExport`）、响应 JSON、错误码均不变；数据库表结构与索引不变。回滚只需还原单文件代码。

## 9. 待实现清单（按 rd-workflow 后续 Phase）

- [x] **Phase 2（api-define）**：已确认无 OpenAPI/InnerAPI 字段变更；逐项核对 `design-docs/api-define/InnerAPI接口定义/ai-route.md` 与 `AiRouteDataExport`/`RouteTableExport`/`RouteRuleExport` 结构、`RouteRulesTypeAPIKey="apikey"` 等常量、`TargetAffinity` 默认值及未变更返回 `Data:null` 均一致，未修改 api-define 文件。
- [x] **Phase 3（sys-design）**：已更新 `design-docs/sys-design/details/InnerAPI配置导出与版本控制.md`（§4.9 结构体补 `TargetAffinity`、生成流程与固定 6 SELECT 事务说明，§8 性能优化第 1–2 点）、`design-docs/sys-design/details/路由规则管理.md`（§7.3 批量预加载与 map 查找说明）、`design-docs/sys-design/模型层设计文档.md`（§4.9 `AIRouteGenerator` 读取顺序）及 `design-docs/sys-design/summary.md`（对应索引摘要）。未新增独立 details 文件。
- [x] **Phase 4（代码实现）**：已修改 `model/imods/ai_route_exporter.go` 的 `AIRouteGenerator`（`globalRouteRules` 之后一次 `FetchAllRouteRules` 建 `routeRulesByID`，两处 ByID 单查改为 map 查找，错误前缀 `fetch all route rules error: `），并将 `TestAIRouteExporter_AIRouteGenerator` 旧 `fetchByIDFn` fixture 迁移为带 `ID` 的 `allFn`。`go test ./model/imods/... ./endpoints/innerapi_v1/ai_route/...` 已通过。
- [x] **Phase 5（单元测试）**：已在 `model/imods/ai_route_exporter_test.go` 补齐 4 个新测试（批量去重零单查与不同规则映射/绑定顺序、悬空与无效引用对照、批量报错中断且 `upserted` 为空、零引用仍单次预加载），并在 `storage/rdb/route_rules/route_rules_all_test.go` 新增 `TestFetchAllRouteRules_MatchesFetchByID`。环境无 `make`，用等价 `go test` 命令执行：`./storage/rdb/route_rules/...`、`./lib/... ./endpoints/...` 全量 PASS；`go test -gcflags="-N -l" -coverprofile=<临时文件> ./model/...` 全量 PASS，`model` 总覆盖率 **85.6% ≥ 70%**（`model/imods` 90.8%，临时文件已删除）。
- [x] **Phase 6（集成测试设计文档）**：已读取 `ai-gateway-api-integration-test-design` SKILL.md 并按其 12 项清单逐项核对。新建 `test/integration/tests/innerapi/ai_route/design.md`（模块概述、合同参数表、OpenAPI snake_case 入参 vs InnerAPI PascalCase 导出键对照、IN-9-007～012 详细设计、12 家族适用性矩阵），同步更新 `test/integration/tests/innerapi/design.md`（§3 统计、§14.2 补 `Data.TargetAffinity`、§14.3 补登 001～012、§14.4 补齐 003～012 详细设计；合计按列内各项算术和修正为 44）。新增 6 个用例：IN-9-007 三级绑定与字段精确映射、IN-9-008 `version` 矩阵与 `Data:null` 原文、IN-9-009 版本单调与局部变更隔离、IN-9-010 真实 DB 悬空 `route_rules_id` 跳过与恢复、IN-9-011 PATCH 省略保留/422 零变更/防泄漏、IN-9-012 删除后导出与级联收敛。明确不在本地回环集成测试写 SQL 数或 RTT 脆弱断言。
- [x] **Phase 7（集成测试代码）**：新增 `test/integration/tests/innerapi/ai_route/ai_route_batch_test.go`，在 `TestInnerAPI_AiRoute_BatchPreloadRegression` 下以 `t.Run` 实现 IN-9-007～012（所有 setup 写请求均 `AssertSuccess`，使用 `testutil.Unique*`/`RandomString` 唯一命名、`testutil.OpenDB(t, sm)` 及 LIFO `t.Cleanup`）。已先执行 `go build -o ai-gateway-api.exe .` 重建二进制（被 `.gitignore` 忽略，留待 Phase 9 回归后清理），在 `test/integration` 下运行 `go test -v -count=1 -timeout 240s ./tests/innerapi/ai_route/...` **PASS**（新增 6/6 PASS；包内既有活跃 5 个 PASS、原有 `IN-9-002` 保持 Skip）。本机 3306 无监听，实际走默认自动回退的 SQLite 后端。调试过程中同步修正了两处新设计文档与测试的预期（不涉及生产代码改动）：①生产 `lib/xreq.Result` 自 2026-07-27 起不含 `WorkMode`，移除该无关断言并在 `api-changes.md` 和两份集成设计文档注明旧示例差异；②IN-9-012 按既有“按存活 Key 回溯生成 Entity 表”语义改为两 Key 三段删除流程，精确验证中间态 Entity 表保留/失去引用后消失/删 Entity 级联清行且导出内容不变时版本幂等（`B3.Version == B2.Version`）。
- [x] **Phase 8（schema 测试）**：接口字段无变更，核对 `AIRouteSchema`（`Version`/`RouteRules`/`ApikeyRouteTableBindings` Required，`TargetAffinity` object）无需改定义。将 `innerapi_schema_test.go` 中 `testAIRouteSchema` 原先 `if resp.Data != nil && string(resp.Data) != "null"` 的空 if 跳过逻辑去掉，改为无条件 `testutil.AssertSchema`（不带 `version` 首拉按合同恒返回 Data 对象，`AssertSchema` 本身会在 `null` 时报 Required 缺失）。运行 `go test -count=1 -timeout 280s ./tests/schema/...` 三个包全部 PASS（`innerapi` 2.203s、`openapi` 2.626s、`report` 0.138s）。
- [x] **Phase 9（回归验证）**：先重新执行 `go build -o ai-gateway-api.exe .`，再在 `test/integration` 下用 `-p 2 -count=1` 运行 5 组相关集成包（匹配 8 个包：`innerapi/ai_route`、`innerapi/mod_api_key`、`global_route_rules/get`、`global_route_rules/update`、`route_tables/list`、`route_target_affinity/{audit,get,update}`），全部 PASS（EXIT_CODE=0，总耗时 23.2s，首次运行默认探测 3306 未监听而回退 SQLite）；随后补充指定 `AIAPI_MYSQL_DSN="root@tcp(127.0.0.1:3307)/"` 在本机 MySQL 8.4.9（监听 3307）后端复跑上述 8 个包 + `tests/schema/innerapi` 共 **9 个包全部 PASS**（总耗时约 25s，含 `ai_route` 新增 6 例的 MySQL 实库验证）。加上 Phase 8 已通过的 schema 包，集成/schema 全部全绿。单元回归 `go test -gcflags="-N -l" ./model/...`（`make test-model` 等价命令）全部 PASS。根目录二进制受 `.gitignore` 忽略、不进入 Git 跟踪。
- [x] **Phase 10（收尾）**：已核对代码注释与 `sys-design`/`modifications` 文档一致、无残留 N+1 描述；新测试文件许可证头与同目录既有文件对齐（本机未安装 `license-eye`）；`git status` 仅含预期代码/测试/文档改动与 `.gitignore` 忽略的新构建二进制，无临时 coverage/日志文件混入；已汇总交付清单与遗留风险。全程未执行 `git commit` / `git push`。

## 10. 本机 MySQL 实测性能对比摘要（修复前 vs 修复后）

在本机 MySQL 8.4.9（`127.0.0.1:3307`）上用合成数据（100 Key / 60 个 Key 级规则 / 10 个带规则 Entity 被共享挂载，对应修复前 **160 次 ByID 单查、165 条 SELECT**）做了同库 A/B 实测：基线二进制通过 `go build -overlay` 仅把导出器替换为 `HEAD` 版本构建，修复版用当前工作树构建。用进程间 TCP 突发延迟代理在应用与 MySQL 之间注入等效跨机房 RTT（25/50/100 ms），用 MySQL general log 精确核对单次请求的 SQL/Prepare/Execute 数（完整方法与明细见 `design-changes.md` §10）。

| 场景（模拟链路 RTT） | 修复前耗时（均值） | 修复后耗时（均值） | 加速比 | conf-agent 1500 ms 预算探针（修复前 → 修复后） |
|----------------------|-------------------|-------------------|--------|----------------------------------------------|
| 全量 `version=0` — RTT 0 ms（本地回环） | 121.6 ms（n=20） | 9.3 ms（n=20） | **13.1×** | 成功 → 成功 |
| 全量 `version=0` — RTT 25 ms | 8,679.7 ms（n=3） | 292.5 ms（n=3） | **29.7×** | **超时** → 成功 |
| 全量 `version=0` — RTT 50 ms | 16,912.3 ms（n=2） | 568.3 ms（n=2） | **29.8×** | **超时** → 成功 |
| 全量 `version=0` — RTT 100 ms | 33,430.1 ms（n=1） | 1,117.2 ms（n=1） | **29.9×** | **超时** → 成功 |
| 未变更轮询（带当前 version）— RTT 0 ms | 116.8 ms（n=10） | 7.9 ms（n=10） | **14.8×** | 成功 → 成功 |
| 未变更轮询（带当前 version）— RTT 25 ms | 8,678.9 ms（n=3） | 292.4 ms（n=3） | **29.7×** | **超时** → 成功 |
| 未变更轮询（带当前 version）— RTT 50 ms | 16,940.1 ms（n=2） | 568.4 ms（n=2） | **29.8×** | **超时** → 成功 |
| 未变更轮询（带当前 version）— RTT 100 ms | 33,488.4 ms（n=1） | 1,117.4 ms（n=1） | **30.0×** | **超时** → 成功 |

关键结论：

1. **SQL 数精确核验**：MySQL general log 实测修复前全量/未变更轮询均为 **165 条 SELECT**（`route_rules` 161 条，其中 `WHERE id = ?` 的 `Prepare` 恰好 160 次）；修复后均固定为 **6 条 SELECT**（`route_rules` 从 161 降到 2 条），SQL 数减少 **96.4%**。
2. **网络往返放大效应**：参数化 SQL 在驱动默认模式下走 `PREPARE + EXECUTE`（一次 SQL 两次网络往返），修复前总协议命令往返约 329 次、修复后约 10–11 次；延迟与 RTT 呈严格线性（修复后斜率约 11 ms/ms RTT），实测与“约 11 次往返”模型完全吻合。
3. **未变更轮询同样受益**：修复前即便携带最新版本号、内容未变，`version` 判等发生在全量生成之后，远端 RTT ≥ 25 ms 时轮询同样超过 8.6 s 而超时；修复后未变更轮询与全量拉取耗时几乎相同（~292 ms @25 ms RTT、~1.12 s @100 ms RTT）。
4. **正确性同步验证**：同一数据库内容下修复前后返回的 `Data`（剔除 `Version` 字段后深度比较）**完全一致**；另用本机 MySQL 后端运行了 `innerapi/ai_route`、`mod_api_key`、`global_route_rules`（get/update）、`route_tables/list`、`route_target_affinity`（audit/get/update）及 `schema/innerapi` 共 9 个集成/schema 包，全部 PASS。

> 注意 100 ms RTT 下修复后余量约 0.38 s（1.12 s vs 1.5 s），因为全局规则与 `config_versions` 两条参数化点查仍各占 PREPARE+EXECUTE 2 次网络往返。生产机房 RTT 若接近或超过 130 ms，需上线后在真实链路复测确认（§9 验收项），必要时后续将这两处简单点查改为非参数化直查以再省约 2 次往返。
