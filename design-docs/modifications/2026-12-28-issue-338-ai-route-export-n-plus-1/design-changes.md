# Issue #338 详细设计：`AIRouteGenerator` 路由规则批量预加载消除 N+1

## 1. 现状调用链与事务边界

入口链路：

1. `endpoints/innerapi_v1/ai_route/export.go:37-44` `ExportAction` 解析 `version` 后调用 `container.AIRouteExporter.ConfigExport(req.Context(), param.Version)`。
2. `model/imods/ai_route_exporter.go:110-130` `ConfigExport` 调用 `versionControlManager.ExportConfig(ctx, "ai_route", e.AIRouteGenerator)`。
3. `model/iversion_control/version_control.go:89-117` `ExportConfig` 调用 `itxn.ExecuteWithRetry(ctx, vcm.txn, fn)`，内部进入 `RDBTxnStorager.AtomExecute`（`storage/rdb/txn/txn.go:36-43`）开启事务，最终由 `lib.RDBTxnExecute`（`lib/xdb.go:130-141`）以 `handler(dc)` 调用闭包，`dc` 为持有当前 `*sql.Tx` 的 `*lib.DBContext`（同时实现 `context.Context`）。
4. 闭包内依次执行：
   - `generator(ctx)` 即 `AIRouteGenerator(ctx)`（详见下表）；
   - `DataWithoutVersion.UpdateVersion(ZeroVersion)` 后 `Sign` 计算 MD5（`version_control.go:95-102`）；
   - `UpsertConfigLastExportedVersion`（`storage/rdb/version_control/version_control.go:47-135`）先 SELECT 该 Topic 最新行；签名一致直接返回旧版本，否则 INSERT 新版本（MySQL 事务内先 `SAVEPOINT`，成功后 `RELEASE SAVEPOINT`）；
   - `UpdateVersion(lrv.version)` 写回实际版本。
5. `ConfigExport` 最后比较 `conf.Version == lastVersion`（`ai_route_exporter.go:125`），相等返回 `(nil, nil)`，HTTP 层输出未变更响应；否则返回完整配置。

修复前 `AIRouteGenerator(ctx)` 内的数据库访问顺序（全部串行、同一事务连接）：

| 顺序 | 调用 | 条数 | SQL 说明 |
|------|------|------|----------|
| 1 | `apiKeyStorager.FetchAPIKeyList(ctx, &api_key.APIKeyFilter{})`（`:134`） | 1 | `api_keys` 全量 SELECT（filter 无 Page/PageSize，`newAPIKeyFilterToParam` 不设 LIMIT） |
| 2 | `entityStorager.FetchEntityList(ctx, &entity.EntityFilter{})`（`:139`） | 1 | `entities` 全量 SELECT（`entityFilterToParam` 空条件返回 `nil`，无 LIMIT） |
| 3 | `routeRulesStorager.FetchRouteRules(ctx, global, &globalOwner)`（`:151`） | 1 | `route_rules` 按 `type='global' AND owner='global'` 点查（走 `uk_type_owner`） |
| 4 | Key 循环内 `FetchRouteRulesByID(ctx, *apiKey.RouteRulesID)`（`:168`） | `M_key` | 每个 `RouteRulesID != nil` 的 Key 一次 `WHERE id=?`，不做跨 Key 去重 |
| 5 | 每个 Key 的 Entity 祖先循环内 `FetchRouteRulesByID(ctx, *entity.RouteRulesID)`（`:187`） | `M_entity` | 沿 `ParentID` 每命中一层带 `RouteRulesID` 的 Entity 一次 `WHERE id=?`；同一祖先被 100 个 Key 共享会查 100 次 |
| 6 | `targetAffinityManager.Get(ctx)`（`:215`） | 1 | `target_affinity_config` 列表查询 `ORDER BY id ASC` 取首行（`storage/rdb/target_affinity/target_affinity.go:43-61`） |
| 7 | `UpsertConfigLastExportedVersion` 内 `latestConfigVersion` | 1 | `config_versions` 按 `name` + `ORDER BY version DESC, id DESC` 查最新行；仅内容变化时再 INSERT |

即配置未变时 SELECT 总数为 `5 + (M_key + M_entity)`，记 `M = M_key + M_entity`；线上 `M ≈ 166` 对应约 171 条 SELECT，且每个 RTT 都是远端机房 20–100 ms 量级。`ExportConfig` 的重试闭包要求幂等：当前 generator 只读库 + 组装新对象，无副作用，修复后继续保持这一性质。

## 2. 修复后数据流与 SQL 计数

`AIRouteGenerator` 改为先读取三类基础数据（API-Key 列表、Entity 列表及 `entityMap`、Global 规则）和**一次全量 `route_rules` 预加载**，随后在纯内存中完成 Key 与 Entity 祖先链匹配：

1. 读取 `apiKeys`（1 SELECT），逻辑不变。
2. 读取 `entities` 并建 `entityMap`（1 SELECT），逻辑不变。
3. 读取 `globalRouteRules`（1 SELECT，保留 `FetchRouteRules` 点查），逻辑不变。
4. **新增**：调用 `e.routeRulesStorager.FetchAllRouteRules(ctx)`（1 SELECT）构建 `routeRulesByID map[int64]*shared.RouteRulesParam`。
5. 遍历 `apiKeys`（纯内存）：Key 级查 `routeRulesByID`，Entity 祖先链查 `routeRulesByID`，Global 级沿用 `globalRouteRules`；`convertToRouteTableExport` 只读 `Rules` 并新建导出结构体，绑定列表顺序与覆盖语义不变。
6. `targetAffinityManager.Get(ctx)`（1 SELECT）与 `ExportConfig` 版本签名/落库逻辑完全不变。

修复后 SQL 清单（未变更轮询）固定为：

| 表 | 语句数 | 访问方式 |
|----|--------|----------|
| `api_keys` | 1 SELECT | 全量扫描（原有，Key 绑定导出本就需要全量 Key） |
| `entities` | 1 SELECT | 全量扫描（原有，Entity 层级 map 本就需要全量 Entity） |
| `route_rules`（Global） | 1 SELECT | `uk_type_owner(type, owner)` 唯一索引点查 |
| `route_rules`（批量预加载） | 1 SELECT | 主表一次顺序读（无分页），替代全部 ByID 点查 |
| `target_affinity_config` | 1 SELECT | 主键顺序取首行（原有） |
| `config_versions` | 1 SELECT | `name` 索引读最新版本行（原有） |

合计未变更时 **6 条 SELECT + BEGIN/COMMIT**（变更时 **6 SELECT + 1 INSERT**，MySQL 下另有原有 `SAVEPOINT`/`RELEASE SAVEPOINT` 两条 exec）。网络协议往返数不等于 SQL 条数：go-sql-driver 默认 `InterpolateParams=false`，带 `?` 参数的 SQL 各需 `PREPARE + EXECUTE` 两次协议往返——本端点修复后 `global route_rules` 与 `config_versions` 两条点查各含 2 次往返，加上 4 条无参 SELECT 和 BEGIN/COMMIT，实际约 **11 次协议往返**。本机 MySQL + RTT 注入实测（详见 §10）：100 ms RTT 下约 **1.12 s**，低于 conf-agent `ConfTaskTimeoutMs = 1500` 预算（较修复前同环境 ~33.4 s 快约 30 倍）。若线上机房 RTT 接近/超过 130 ms 导致余量不足，可进一步评估非参数化无参 SQL 或响应压缩，无需恢复单查。

## 3. 代码设计（`model/imods/ai_route_exporter.go`）

### 3.1 预加载位置

放在现有 `globalRouteRules` 查询与错误处理之后（现 `:150-154` 之后）、`routeRules := make(...)` 与 Key 循环之前。放在这里可保持基础查询的错误返回顺序清晰，且预加载失败时不进入内存遍历。不增加条件分支（即使没有任何 Key 配置规则也固定发 1 条全量 SELECT，换取 SQL 数恒定与代码最简单）。

新增代码：

```go
allRouteRules, err := e.routeRulesStorager.FetchAllRouteRules(ctx)
if err != nil {
    return nil, fmt.Errorf("fetch all route rules error: %s", err.Error())
}
routeRulesByID := make(map[int64]*shared.RouteRulesParam, len(allRouteRules))
for _, rr := range allRouteRules {
    if rr != nil && rr.ID != nil {
        routeRulesByID[*rr.ID] = rr
    }
}
```

要点：

- 错误包装沿用本文件既有风格（`fetch ... error: %s`，见 `:136`、`:141`、`:153`），不引入新的错误类型或 HTTP 状态码；SQL 层错误最终仍由框架按数据库异常处理，与原 ByID 查询失败一致。
- `rr != nil && rr.ID != nil` 防御 nil 元素及 nil `ID`（生产 `routeRulesDataToParam` 恒填 `ID`，防御是为了保护手写 mock 和未来实现变更）。主键唯一，map key 不会冲突。
- 不改动 `FetchRouteRules(global)`：原因见 `change-summary.md` §4（返回 DTO 无 `Type`/`Owner`，无法可靠区分全局行）。

### 3.2 循环内替换

Key 级分支（现 `:167-177`）由：

```go
if apiKey.RouteRulesID != nil {
    routeRulesParam, err := e.routeRulesStorager.FetchRouteRulesByID(ctx, *apiKey.RouteRulesID)
    if err != nil {
        return nil, err
    }
    if routeRulesParam != nil && routeRulesParam.Enabled != nil && *routeRulesParam.Enabled {
```

改为：

```go
if apiKey.RouteRulesID != nil {
    routeRulesParam := routeRulesByID[*apiKey.RouteRulesID]
    if routeRulesParam != nil && routeRulesParam.Enabled != nil && *routeRulesParam.Enabled {
```

Entity 祖先链分支（现 `:186-196`）由：

```go
if entity.RouteRulesID != nil {
    routeRulesParam, err := e.routeRulesStorager.FetchRouteRulesByID(ctx, *entity.RouteRulesID)
    if err != nil {
        return nil, err
    }
    if routeRulesParam != nil && routeRulesParam.Enabled != nil && *routeRulesParam.Enabled && entity.Name != nil {
```

改为：

```go
if entity.RouteRulesID != nil {
    routeRulesParam := routeRulesByID[*entity.RouteRulesID]
    if routeRulesParam != nil && routeRulesParam.Enabled != nil && *routeRulesParam.Enabled && entity.Name != nil {
```

除上述两处外，`AIRouteGenerator` 其余代码（包括 `apiKey.Key == nil` 跳过、`entity` 不存在 `break`、`tableKey` 格式、`bindingList` 追加顺序、`bindings` 写入条件、`TargetAffinity` 组装和 `ZeroVersion` 初值）一行不改。改动后文件不再调用 `FetchRouteRulesByID`；`fmt` 包仍被多处使用，import 不变。

## 4. 语义等价性与边界场景

| 场景 | 修复前行为 | 修复后行为 | 是否一致 |
|------|------------|------------|----------|
| `RouteRulesID` 为 `nil` | 不调用 ByID，跳过该级 | 不查 map，跳过该级 | 一致 |
| `RouteRulesID` 指向已删除/不存在的 `route_rules.id`（悬空引用） | `FetchRouteRulesByID` 命中 `one == nil`，返回 `(nil, nil)`，调用方跳过该级、继续其余层级与 Key | `routeRulesByID[id]` 不存在返回 `nil`，跳过该级、继续其余层级与 Key | 一致（**不新增 404/500 错误**） |
| 同一规则被多个 Key 引用或被多个 Key 的共同祖先引用 | 重复执行多次相同 `WHERE id=?`，返回内容相同 | map 查找 O(1) 命中同一指针 | 导出结果一致，查询数从重复多次降为一次预加载覆盖 |
| 返回项 `Enabled` 为 `nil` 或 `*Enabled == false` | 条件不成立，不建表、不加绑定 | 条件不变 | 一致 |
| `route_rules.rules` JSON 解析 | 两条路径都走 `routeRulesDataToParam`（`storage/rdb/route_rules/route_rules.go:270-274`），行为相同（含忽略 unmarshal error 的既有行为） | 同左 | 一致 |
| `route_rules` 读取发生 DB 错误/连接中断/ctx 超时 | 首个出错的 ByID 立即 `return nil, err`，整单失败、事务回滚、不写 `config_versions` | `FetchAllRouteRules` 出错即 `return nil, fmt.Errorf(...)`，整单失败、事务回滚、不写 `config_versions` | 一致（错误文本增加 `fetch all route rules error: ` 前缀，HTTP 错误类型不变） |
| Global 规则不存在 / `Enabled=false` | `FetchRouteRules` 返回 nil 或 disabled，循环内不生成 `global_default`（代码 `:201`） | 未改动该分支 | 一致 |
| 同一 Key 的 Entity 链中祖先同名或共享规则导致的 map 覆盖、`bindingList` 顺序 | `routeRules[tableKey]` 覆盖写、`bindingList` 按 Key → 自底向上 Entity → Global 顺序 append | 循环与 append 代码完全未动 | 一致 |
| 事务快照一致性 | generator 内所有查询使用传入 `ctx`，命中 `NewBFEDBContext` 的 `ctx.(*lib.DBContext)` 分支复用同一 `*sql.Tx`（`stateful/config_database.go:150-153`） | 新增的 `FetchAllRouteRules(ctx)` 同样传该 `ctx`，不改开新事务 | 一致（同一 RR 快照，不存在批量查询读到另一时刻数据的问题） |
| `itxn.ExecuteWithRetry` 整事务回放 | 闭包内无外部副作用，重跑重新查询组装 | 新增 map 为闭包内局部变量，每次重跑重建 | 一致 |
| 共享指针并发安全 | 每次单查返回独立对象 | 多个查找位置可共享同一 `*RouteRulesParam` 指针；但 `convertToRouteTableExport` 只读其 `Rules` 并分配全新 `RouteTableExport`/`RouteRuleExport` 等结构体（`ai_route_exporter.go:263-308`），不回写 `RouteRulesParam`；且 generator 单 goroutine 顺序执行 | 安全 |

## 5. `route_rules` 规模与增长趋势评估

- **表约束与唯一性**：`db_ddl.sql:602-612` 定义 `id` 自增主键、`UNIQUE KEY uk_type_owner(type, owner)`、`INDEX idx_enabled(enabled)`，`rules` 为 `TEXT`。
- **写入入口枚举**：
  - API-Key 创建/更新携带 `RouteRules`（`model/api_key/api_key.go:872,989`）：每 Key 至多一条，`type=apikey`（常量见 `model/shared/types.go`），`owner` 为内部 Key ID；
  - Entity 创建/更新携带 `RouteRules`（`model/entity/entity_manager.go:143,377`）：每 Entity 至多一条，`type=entity`，`owner` 为 `entity_id`；
  - Global 确保/更新（`model/route_rules/route_rules.go:76-88,128-176`）：`type=global, owner='global'`，至多一行（DDL 初始化也已 `INSERT IGNORE` 默认行，`db_ddl.sql:717`）。
- **清理路径**：API-Key 删除（`api_key.go:740-742`）与 Entity 删除（`entity_manager.go:489-491`）均在各自事务内先删关联 `route_rules` 行；`RouteRulesManager.DeleteRouteRules` 也走同一 storager。产品接口 `/route-tables` 仅开放 GET 列表，不提供任意 `owner` 建表入口。
- **结论**：在线行数 `R ≤ 1 + K_with_rules + E_with_rules ≤ 1 + K + E`，随 Key/Entity 规模同阶增长而非历史操作次数无限累积。生成器原本就常驻全量 `apiKeys`、`entities` 切片以及最终导出 `RouteRules` map（导出 JSON 本身包含所有被引用规则的全量展开副本），多出的 `allRouteRules` 切片和 map 只持有一份指针引用，内存增量极小。全表 SELECT 无需 `IN` 列表长度限制或分块逻辑。
- **何时重新评估方案 B**：若未来业务支持不依附 Key/Entity 的独立大规模路由表，或线上统计发现大量未被任何 Key/Entity `route_rules_id` 引用的残留大 `rules` 行导致全表扫描变慢，可在不改 `shared.RouteRulesStorager` 接口的前提下，用窄接口断言调用已有的 `FetchRouteRulesByIDs`（按 500 个 ID 分块、空集合跳过），只拉取实际引用集合。

## 6. 不在本次范围内的问题说明

### 6.1 “配置未变化仍先跑 generator”

- 机制原因：`ExportConfig` 的版本机制以导出内容 MD5 作为变更判据（`model/iversion_control/version_control.go:95-104`），必须先有 `DataWithoutVersion` 才能签名；`ConfigExport` 的 `lastVersion` 参数又在 `ExportConfig` 之后比对（`ai_route_exporter.go:125`）。
- 为什么不顺手改：在 generator 前用 `lastVersion` 比对 DB 最新 `config_versions.version` 做短路，需要给 `VersionControlManager` 增加导出查询方法（字段 `storager`/`txn` 为私有）并处理 `version=0`/首次拉取仍须全量生成的情况；加进程缓存则有多 pod 一致性风险。本 issue 的直接病因是单事务内 `O(M)` 次 RTT；消除 N+1 后未变更轮询固定 6 条 SELECT，已能满足 1500 ms 约束。若后续希望把所有 `ExportConfig` Topic 的未变更轮询都降到 1 条版本查询，建议另立优化 issue 在 `iversion_control` 层统一设计。

### 6.2 Entity 祖先环防御与导出内容裁剪

- 祖先循环 `for currentEntityID != nil && *currentEntityID != ""` 的终止依赖现有 Entity `ParentID` 校验（不在本 issue 范围）；本方案不改动该循环控制流，仅把内部 DB 点查换成内存查找，不引入新的环风险（若链无环则迭代次数与原来完全一致，有环时也不会因本改动新增 SQL）。
- `routeRules` map 中未被任何 Key 引用的规则本来就不会写入（只有进入某个 Key 绑定才写入 `routeRules`），预加载 map 本身不会外泄到 JSON 输出，因此导出字节内容与签名结果不变。

## 7. 测试方案

### 7.1 现有测试必须同步调整

`model/imods/mocks_test.go` 的 `fakeRouteRulesStorager` 已经具备所需字段与方法（`:355-372`、`:440-458`）：

- `allFn func(ctx context.Context) ([]*shared.RouteRulesParam, error)`；
- 计数器 `fetchedAll`（`FetchAllRouteRules` 每次调用 +1）；
- 切片 `fetchedByID`（`FetchRouteRulesByID` 每次调用 append id）；
- 切片 `fetched`（`FetchRouteRules` 每次调用 append 调用参数）。

**无需新增 mock 字段，也无需改任何其他包里的 `RouteRulesStorager` fake。**

`model/imods/ai_route_exporter_test.go` 需调整：

1. `TestAIRouteExporter_AIRouteGenerator`（`:145-234`）：
   - 当前用例只配置了 `fetchByIDFn`（`:190`）且返回的 `RouteRulesParam` **未设置 `ID`**。切换到 `FetchAllRouteRules` 后该测试若不修改会因 `allFn == nil` 返回空切片而缺少 `apikey_...`/`entity_...` 表导致断言失败。
   - 改为设置 `allFn` 返回两个元素：`{ID: &routeRulesID, Enabled: ..., Rules: ...}` 和 `{ID: &entityRouteRulesID, Enabled: ..., Rules: ...}`（Key 规则与 Entity 规则可分别给不同 `Model`/`Name` 以验证映射不串号）。
   - 断言保留原有 `RouteRules`、`ApikeyRouteTableBindings` 断言，并追加：`assert.Empty(t, routeRulesStore.fetchedByID)`、`assert.Equal(t, 1, routeRulesStore.fetchedAll)`、`assert.Len(t, routeRulesStore.fetched, 1)`（仅 Global 一次 `FetchRouteRules`）。
2. `TestAIRouteExporter_AIRouteGenerator_NoGlobal`、`TestAIRouteExporter_AIRouteGenerator_TargetAffinity` 等未设置 `RouteRulesID` 的用例：默认 fake `FetchAllRouteRules` 返回 nil 即可通过，无需改动。
3. `endpoints/innerapi_v1/ai_route/export_test.go` 的 `fakeRouteRulesStorager.FetchAllRouteRules` 已实现并返回 nil（`:116-118`），接口不变，该包测试无需修改。

### 7.2 新增模型层用例（放在 `model/imods/ai_route_exporter_test.go`）

建议新增以下测试函数：

1. `TestAIRouteExporter_AIRouteGenerator_BatchPreloadDeduplicatesLookups`
   - 构造 3 个 Key：Key1 挂载 Entity 子节点（Entity 父节点也有规则），Key2 也挂载同一子节点（共享祖先规则）且 Key1/Key2 配置同一个 `RouteRulesID`；Key3 的 `Key` 字段为 nil（触发既有 `continue`）。
   - `allFn` 返回对应 2 条启用规则（含 `ID`）；`fetchByIDFn` 设置为一旦被调用就 `t.Errorf` 并返回错误的哨兵函数。
   - 断言：无错误；`fetchedByID` 为空、`fetchedAll == 1`；Key1 的绑定顺序严格为 `apikey_...` → 子 Entity `entity_...` → 父 Entity `entity_...` → `global_default`（配 `fetchFn` 返回启用的 Global 规则）；`RouteRules` 中各表 `Rules` 内容与对应规则一致。
2. `TestAIRouteExporter_AIRouteGenerator_MissingAndInvalidRuleRefs`
   - 覆盖：
     - Key 的 `RouteRulesID` 指向 map 中不存在的 ID（模拟悬空引用）；
     - Entity 的 `RouteRulesID` 指向不存在的 ID，同时其 `Name` 为 nil 或规则 `Enabled=false` / `Enabled=nil`；
     - `allFn` 返回切片中混入 `nil` 元素和 `&shared.RouteRulesParam{ID: nil, ...}`；
     - 另一个正常引用的 Key/规则存在。
   - 断言：不返回错误，悬空/无效项被静默跳过且不生成对应表/绑定；正常规则仍正确导出（含其祖先链其余层）。
3. `TestAIRouteExporter_AIRouteGenerator_FetchAllRouteRulesError`
   - `allFn` 返回 `errors.New("route rules batch failed")`。
   - 直接调 `AIRouteGenerator`：断言 `err != nil`、`strings.Contains(err.Error(), "fetch all route rules error")` 且 `data == nil`。
   - 另起一次走 `ConfigExport`（`versionControlManager` 使用带计数 `upsertFn` 的 `fakeVersionControlStorager`）：断言返回错误、`upsertFn` 未被调用（事务内失败不会触碰 `config_versions`）。
4. `TestAIRouteExporter_AIRouteGenerator_NoRefsSinglePreload`
   - 所有 Key/Entity 的 `RouteRulesID` 均为 nil；断言 `fetchedAll == 1`、`fetchedByID` 为空，Global 导出行为与原来一致。

### 7.3 存储层等价性测试（建议补充，不改生产代码）

在独立新文件 `storage/rdb/route_rules/route_rules_all_test.go`（避免与 #337 新增的 `route_rules_test.go` 冲突）中采用相同 SQLite `:memory:` 建表模式新增 `TestFetchAllRouteRules_MatchesFetchByID`：

- 写入 API-Key、Entity、Global 三种类型共 4 行（含 1 行 `enabled=false`、不同 JSON rules）；
- 调 `FetchAllRouteRules(ctx)` 得切片，断言长度正确，逐项非 nil 且 `*got[i].ID != 0`；
- 对每一项 `got[i]` 调 `FetchRouteRulesByID(ctx, *got[i].ID)`，用 `assert.Equal(t, single, got[i])` 验证两者深度相等（覆盖 `ID`、`Enabled`、`Rules` 完全一致这一 map 查找等价性的根基）。

### 7.4 验证命令

```bash
go test ./model/imods/... ./endpoints/innerapi_v1/ai_route/... ./storage/rdb/route_rules/...
make test-model
make test-model-cover-gate
make test
```

（`model` 语句覆盖率需保持 ≥ 70% 门槛。）

## 8. 系统设计文档同步清单（代码实施 Step 4 一并完成）

1. `design-docs/sys-design/details/InnerAPI配置导出与版本控制.md`
   - **§4.9（当前 `:285-304`）**：在“生成流程”中写明：`api_keys`、`entities` 各一次全量查询，`route_rules` 通过一次 `FetchAllRouteRules` 批量预加载并建 `ID → RouteRulesParam` map，Global 规则保留一次 `FetchRouteRules(global, global)` 查询；Key 级和 Entity 祖先级规则全部从 map 读取，map 未命中（悬空 `route_rules_id`）静默跳过；全部读取位于 `ExportConfig` 的同一事务内。顺带说明未变更轮询 generator + 版本检查固定为 6 条 SELECT（避免读者误以为 `FetchRouteRules` 或亲和读取是 N 次）。该节 `AiRouteDataExport` 结构体示例目前漏写了已上线的 `TargetAffinity` 字段，可在本次同步时按 `ai_route_exporter.go:31-36` 补上。
   - **§8 性能优化第 2 点（当前 `:455`）**：原文“`ai-route` 每次导出仍全量读取所有 API-Key / Entity，数据量大时建议参考 `mod-api-key` 进行批量预加载或加缓存”容易误导（`ai-route` 的 Key/Entity 全量读取是导出绑定所必需的，真正的 N+1 在 `route_rules`）。改为：`ai-route` 的路由规则已完成一次全量预加载（单次请求固定 6 条 SELECT，无 Key/Entity 级 N+1）；`api_keys`、`entities` 因需生成全量 Key 绑定仍全量读取，若规模进一步增长再评估分片或缓存，缓存需额外处理多 pod 失效一致性。
2. `design-docs/sys-design/details/路由规则管理.md` §7（当前 `:270-308` 伪代码段）
   - 在 §7.3 绑定顺序伪代码前补一句数据读取说明：生成前一次性 `FetchAllRouteRules` 建 `map[int64]*shared.RouteRulesParam`，Key/Entity 的 `route_rules_id` 均从该 map 解析，不再逐条 `FetchRouteRulesByID`；伪代码中的 `enabled` 判断对应 `map[id]` 非 nil 且 `Enabled` 为 true。§7.2 表内 `apikey` 常量说明维持现状，本修复不改规则类型常量。
3. `design-docs/sys-design/summary.md`：本次不新增 `details/` 独立文件，上述既有文档已覆盖该流程，无需改索引；也不另建重复沉淀文档（Step 6 评估结论：改动属于局部查询批量化，复用既有版本控制快照机制，无新增长期独立机制）。

## 9. 验收标准

1. **SQL 数与调用次数**：单测证明任意 Key 数量/层级/重复引用下 `FetchRouteRulesByID` 调用为 0、`FetchAllRouteRules` 恰好 1 次、`FetchRouteRules` 恰好 1 次；在带 SQL 记录（或 MySQL general log/`performance_schema`）的环境对 `GET /inner-api/v1/configs/ai-route?version=0` 抓包/统计，事务内 SELECT 固定为 6 条，与 `K`、`E`、引用次数无关。
2. **导出内容等价**：同一数据库快照下，修复前后 `version=0` 全量响应 JSON 除 `Version` 外深度相等（可用排序无关断言比较 map，或比较规范化 JSON 的 MD5）；携带返回版本再次请求时返回未变更（`Data` 为 null），且 `config_versions` 表不新增行。
3. **边界行为**：构造悬空 `route_rules_id`（测试环境临时绕过级联或手动置引用）时导出成功并跳过该表，不产生 500；停掉或阻断 MySQL 连接时导出快速失败且不写入新版本。
4. **跨机房实测**：在 b、c、d、e 等远端机房 pod 直连 gateway-api 复测 `version=0` 与携带最新版本轮询两种请求，p95/p99 耗时稳定 `< 1500 ms`（预期常态远低于 1 s），conf-agent 不再出现该端点 `ConfTaskTimeout` 超时，各机房 pod 的 inner-api 流量分布恢复均衡。
5. **回归测试**：`model/imods`、`endpoints/innerapi_v1/ai_route`、`storage/rdb/route_rules` 测试全部通过，`model` 覆盖率门禁（≥ 70%）通过。

## 10. 本机 MySQL 修复前后实测性能对比

### 10.1 测试环境与方法（可复现口径）

- **数据库**：本机 MySQL Community **8.4.9**，监听 `127.0.0.1:3307`（独立测试库 `bench338_ab`，执行项目 `db_ddl.sql` 后写入合成数据；测试结束已 DROP 该库，并恢复 `general_log=0`、`log_output=FILE`、清空 `mysql.general_log`）。被测进程启动时挂载本地内存 Redis（miniredis），配置沿用 `test/integration/conf` 模板。
- **A/B 二进制**：
  - 基线（修复前）：`git show HEAD:model/imods/ai_route_exporter.go` 取出原版导出器，通过 `go build -overlay=<overlay.json>` 仅替换这一个文件编译得到 `before.exe`——**除本修复文件外其余代码与修复版逐字节同源**。
  - 修复后：当前工作树 `go build` 得到 `after.exe`。两者共享同一个已预热的 MySQL 库顺序测量。
- **数据规模**：100 个 API-Key（前 60 个配置启用 Key 级 `route_rules_id`，后 40 个为 NULL），每个 Key 挂载到 10 个带启用规则的叶子 Entity 之一（每个叶子被 10 个 Key 共享）；每个叶子 Entity 挂在 1 个 `route_rules_id` 为 NULL 的父 Entity 下；Global 路由规则设为启用。规则正文含 target 与 fallback JSON。由此修复前每次请求的 ByID 次数精确为 `60（Key 级） + 100（Entity 级）= 160` 次，对应 **165 条 SELECT**，规模与 issue 线上“约 166 次 ByID / 约 171 条 SQL”基本一致。
- **RTT 注入（模拟跨机房链路）**：在 gateway-api 与 MySQL 之间放置本地 TCP 延迟代理（`127.0.0.1:<proxyPort>` 转发至 `127.0.0.1:3307`）。代理按双方向交替相位（`phase` 原子 CAS：客户端请求突发 0→1、服务端响应突发 1→0）对每个请求突发注入一次 `rtt/2`、对每个响应突发注入一次 `rtt/2`；多 TCP 块/多 MySQL 分包的响应流只在突发首块注入一次，避免按数据包块数重复放大时延。每次请求总附加网络延时 ≈ `rtt`；连接池在 0ms 附加延时下预热完成后，后续各 RTT 档位动态调整原子延时生效，无重新建池抖动。数据库建库/DDL 绕过代理直连完成。
- **SQL 与协议命令计数**：临时开启 `log_output='TABLE'`、`general_log='ON'`，在单次 HTTP 请求前后 `TRUNCATE mysql.general_log`，统计窗口内 `command_type` 为 `Query`/`Prepare`/`Execute` 的业务记录（排除含 `general_log` 的测量语句与 `SET GLOBAL`）。SQL SELECT 数按 `Query` 中的 SELECT 加 `Execute` 计数，并按表名归类。
- **测量轮次**：全量 `version=0` 在 RTT 0/25/50/100 ms 下分别测 `n=20 / 3 / 2 / 1` 次；携带当前版本的未变更轮询（断言每次返回 `Data: null`）分别测 `n=10 / 3 / 2 / 1` 次。1500 ms 超时探针在全部 SQL 计数测量完成之后单独执行，测完立即终止服务进程，避免超时后服务端残余查询污染 SQL 计数。
- **内容一致性**：记录同一 DB 下修复前后的全量 `Data`，剔除 `Version` 字段后做深度相等比较（`reflect.DeepEqual`），结果 **`true`**。

### 10.2 SQL 与 MySQL 协议命令实测构成（general log）

`version=0` 全量拉取与未变更轮询两种请求在修复前 SQL 构成完全相同、在修复后也完全相同（未变更时内容 MD5 不变，不写 `config_versions`）：

| 指标（单次请求） | 修复前 | 修复后 | 说明 |
|------------------|--------|--------|------|
| SELECT 总条数 | **165** | **6** | 减少 **96.4%** |
| ├ `route_rules` 表 SELECT | **161** | **2** | 修复前 = 160 次 ByID + 1 Global；修复后 = 1 全量预加载 + 1 Global |
| ├ `api_keys` 表 SELECT | 1 | 1 | 全量列表读取 |
| ├ `entities` 表 SELECT | 1 | 1 | 全量列表读取 |
| ├ `target_affinity_config` SELECT | 1 | 1 | 亲和单例读取 |
| └ `config_versions` SELECT | 1 | 1 | 查询最新导出版本（未变更不写库） |
| `COM_STMT_PREPARE`（general log `Prepare`） | **162** | **2** | 修复前含 `WHERE id = ?` 精确 **160 次**、`route_rules` Global 参数点查 1 次、`config_versions` 带参查询 1 次 |
| `COM_STMT_EXECUTE`（general log `Execute`） | **162** | **2** | 与 Prepare 一一对应 |
| 普通 `COM_QUERY`（含非参数 SELECT 与 BEGIN/COMMIT） | 5（3 SELECT + Begin + Commit） | 6（4 SELECT + Begin + Commit） | 非参数 SELECT 含 `api_keys`、`entities`、全量 `route_rules` 等 |
| 事务 BEGIN / COMMIT 数 | 1 / 1 | 1 / 1 | 事务边界未改变 |
| 带响应的网络协议命令往返合计（Prepare+Execute+Query） | **329 次** | **10 次**（实测延迟斜率对应约 11 次，含池连接偶发状态命令） | 解释了为何延迟斜率约为 SQL 条数的近 2 倍 |

### 10.3 全量拉取（`?version=0`）端到端耗时实测

| 模拟链路 RTT | 修复前均值（min~max / n） | 修复后均值（min~max / n） | 平均加速比 | 1500 ms 预算单次探针：修复前 / 修复后 |
|--------------|--------------------------|--------------------------|------------|--------------------------------------|
| 0 ms（本地回环直通） | **121.6 ms**（104.7~155.4 ms / n=20，中位 119.1） | **9.3 ms**（7.0~12.2 ms / n=20，中位 9.3） | **13.1×** | 成功 / 成功 |
| 25 ms | **8,679.7 ms**（8,677.8~8,682.5 ms / n=3，中位 8,678.7） | **292.5 ms**（291.5~293.0 ms / n=3，中位 292.9） | **29.7×** | **超时（>1500 ms）** / 成功 |
| 50 ms | **16,912.3 ms**（16,912.3~16,912.4 ms / n=2） | **568.3 ms**（567.5~569.0 ms / n=2） | **29.8×** | **超时（>1500 ms）** / 成功 |
| 100 ms | **33,430.1 ms**（n=1） | **1,117.2 ms**（n=1） | **29.9×** | **超时（>1500 ms）** / 成功 |

### 10.4 未变更轮询（携带当前 `version`）端到端耗时实测

| 模拟链路 RTT | 修复前均值（min~max / n） | 修复后均值（min~max / n） | 平均加速比 | 1500 ms 预算单次探针：修复前 / 修复后 |
|--------------|--------------------------|--------------------------|------------|--------------------------------------|
| 0 ms（本地回环直通） | **116.8 ms**（102.1~133.8 ms / n=10，中位 121.7） | **7.9 ms**（6.4~10.3 ms / n=10，中位 7.5） | **14.8×** | 成功 / 成功 |
| 25 ms | **8,678.9 ms**（8,672.0~8,684.9 ms / n=3，中位 8,679.8） | **292.4 ms**（290.6~293.8 ms / n=3，中位 292.8） | **29.7×** | **超时（>1500 ms）** / 成功 |
| 50 ms | **16,940.1 ms**（16,914.7~16,965.5 ms / n=2） | **568.4 ms**（567.2~569.7 ms / n=2） | **29.8×** | **超时（>1500 ms）** / 成功 |
| 100 ms | **33,488.4 ms**（n=1） | **1,117.4 ms**（n=1） | **30.0×** | **超时（>1500 ms）** / 成功 |

### 10.5 结论、模型校准与风险说明

1. **复现了 issue 的核心故障机制**：本机模拟链路中 RTT 仅 25 ms 时，修复前单请求就耗时约 **8.7 s**（远超 conf-agent 1.5 s 超时），且未变更轮询同样耗时约 8.7 s——说明 171 条 SQL 的串行开销把 20–100 ms 级跨机房 RTT 放大成了 3–33 s 级响应，即使配置未变也无法幸免。本基准 160 次 ByID（165 SELECT）折算单次 SQL 对应约 330 次协议往返，与线上约 171 条 SQL（M≈166 ByID）对应的规模同阶。
2. **修复收益与模型吻合**：修复后 SQL 固定 6 条，端到端耗时对 RTT 的斜率约为 `11 ms / (1 ms RTT)`——即每次请求约 11 次网络协议往返。`FetchRouteRules(global)` 与 `config_versions` 两条参数化点查因驱动默认 PREPARE+EXECUTE 各占 2 次往返（其余 4 条无参 SELECT 各 1 次，加事务往返），导致 100 ms RTT 实测约 **1.12 s**，比最初按“每 SQL 一次 RTT”估算的 0.8–1.0 s 略高，但相比修复前（同环境 33.4 s）仍快约 **30 倍**。
3. **1500 ms 预算余量**：模拟 RTT ≤ 100 ms 时修复后 8/8 超时探针全部成功（最高 ~1.12 s），而修复前在 RTT ≥ 25 ms 时全部超时。若真实部署机房到 MySQL RTT 超过约 130 ms，100 ms 以上的链路余量会变窄，上线后必须按 §9 做真实跨机房 `p95/p99 < 1500 ms` 验收；若实测逼近上限，可将上述两条参数化点查调整为非参数化安全直查（或评估 `InterpolateParams` 配置影响面）再省约 2 次协议往返（约 0.2 s @100 ms RTT）。
4. **测试临时产物清理**：基准用临时 Go 程序、基线/修复二进制、`bench338_ab` 数据库和 general log 临时表均已清理或恢复原状；`performance_schema` 仅做只读查询未改动全局配置。
