# 设计变更：`/entities` 列表批量预加载、`COUNT(*)` 计数与存在性检查优化

## 1. 总体数据流

### 1.1 修复前（`endpoints/openapi_v1/entity/list.go:45-101`）

```text
EntityListAction
 ├─ BindForm(EntityFilter) + OptionalPagination（无参→paginated=false，否则 clamp）
 ├─ FetchAPIKeyList 无关；调 FetchEntityList(filter with Page/PageSize)
 │   └─ EntityManager.FetchEntityList              [事务 1 开始]
 │       ├─ storager.FetchEntityList + LIMIT（若有）  1 SQL，解析页内 JSON
 │       └─ for each of P entities: populateAssociatedData
 │                                                   每个 Entity 最多 3 次单条 SELECT
 │                                                [事务 1 提交]
 │       └─ populateQuotaBalances(list)            按 unit 分组 MGET，填 quota_plan.balance
 └─ 若 paginated：
     total = len( 第二次 EntityManager.FetchEntityList(filter without Page/PageSize) )
             └─ 对全部 N 个匹配 Entity 再做一遍 populateAssociatedData（最多 3N 条单查 SQL）
                再做一遍 populateQuotaBalances（全部 N 行的余额 MGET 后结果直接丢弃！）
```

另外：
- `entity/delete.go:55` 用 `FetchEntityList({ParentID})` 全量展开只为判断有无子节点；
- `entity_type/delete.go:60` 用 `FetchEntityList({Type})` 全量展开只为判断有无引用；
- `entity/create.go:77` 用 `FetchEntityList({Type, Name})` 全量展开只为重名检查。

### 1.2 修复后

```text
EntityListAction
 ├─ BindForm(EntityFilter) + OptionalPagination（分支、clamp、无参 pageSize=total 逻辑全不变）
 ├─ list = FetchEntityList(filter)                  [原事务内执行]
 │    ├─ storager.FetchEntityList                   1 SQL（补默认 OrderBy id ASC），只取请求范围行
 │    └─ populateAssociatedDataBatch(list)          最多 3 条关联 IN（ID 去重非空，空集跳过，分块 500）
 │                                                [事务提交]
 │    └─ populateQuotaBalances(list)（不变）         只针对本次返回 list 的余额做按 unit 分组 MGET
 ├─ 若 paginated：total = int(CountEntityList(filter))
 │      └─ 1 条 SELECT count(*)（复用同一过滤转换，无 LIMIT/OrderBy，0 关联、0 Redis）
 │    否则：total = len(list)（无额外 count SQL）
 └─ 返回 EntityListResponse（字段类型全部不变，Total 保持 int）
```

事务与一致性说明：
- 批量关联查询继续在 `FetchEntityList` 既有 `txn.AtomExecute` 内执行，保持行与关联对象同事务快照语义；
- `populateQuotaBalances` 继续在事务提交后执行，不占 DB 连接等 Redis；Redis 失败仍仅 Warn 日志降级返回主数据（`entity_manager.go:247` 已有行为不变）；
- `COUNT(*)` 单独执行（不开显式事务、不查关联、不读 Redis），与 #337 一样接受 `list` 与 `total` 在并发增删下的瞬时最终一致性。

## 2. `COUNT(*)` 计数链路设计

### 2.1 DAO 层：`TEntityCount`

文件：`storage/rdb/internal/dao/table_entities.go`

仿照 #337 已验证的 `TAPIKeyCount`（`storage/rdb/internal/dao/table_api_keys.go`）实现，**必须包含完整的 `SQLRecord` 计时、`defer record.Print(dbCtx)`（自动上报 `sql_access` Prometheus 指标与 `sql_access` 日志）**，以便 Phase 6/7 集成性能锁能通过监控指标统计 `COUNT(*)` SQL 次数（若漏掉 `record.Print`，`sql_access` 指标不会计数，性能测试会误判漏查或无法区分）：

```go
// TEntityCount returns the number of rows matched by where, ignoring Limit and OrderBy.
func TEntityCount(dbCtx lib.DBContexter, where *TEntityParam) (int64, error) {
	var whereParam TEntityParam
	if where != nil {
		whereParam = *where
	}
	whereParam.Limit = nil
	whereParam.OrderBy = nil
	// 防御非 nil 空切片生成 "entity_id in": [] 触发 gendry 报错
	if len(whereParam.EntityIDs) == 0 {
		whereParam.EntityIDs = nil
	}
	whereMap := internal.Struct2Where(&whereParam)
	if len(whereMap) == 0 {
		whereMap = nil
	}

	build := internal.NewSelectBuilder(tEntityTableName, whereMap, []string{"count(*)"})
	sql, args, err := build.Compile()
	if err != nil {
		return 0, xerror.WrapDaoError(err)
	}

	now := time.Now()
	rows, err := dbCtx.Execer().QueryContext(dbCtx, sql, args...)
	record := &stateful.SQLRecord{
		SQL:  sql,
		Args: args,
		Err:  err,
		Cost: time.Since(now),
	}
	defer record.Print(dbCtx)
	if err != nil {
		return 0, xerror.WrapDaoError(err)
	}
	defer rows.Close()

	var count int64
	if rows.Next() {
		if err := rows.Scan(&count); err != nil {
			record.Err = err
			return 0, xerror.WrapDaoError(err)
		}
	}
	if err := rows.Err(); err != nil {
		record.Err = err
		return 0, xerror.WrapDaoError(err)
	}
	return count, nil
}
```

> 关于 `EntityIDs` 空切片的额外说明：现有 `entityFilterToParam` 在 `EntityIDs` 为非 nil 空切片时 `hasCondition` 为 false，但仍会把 `EntityIDs: filter.EntityIDs`（非 nil 空 slice）赋进 `TEntityParam.EntityIDs`（`table_entities.go:73` 有 `db:"entity_id,in"` 标签），而 `struct2map` 不会跳过非 nil 空 slice，gendry `in` 会报 `errEmptySliceCondition`。`TEntityCount` 上面已加 `len==0` 清空防御；同时在 `entityFilterToParam` 中把 `EntityIDs: filter.EntityIDs` 改为仅在 `len(filter.EntityIDs) > 0` 时赋值（或赋值后立即在空 slice 时置 nil），这样 `FetchEntityList` 主查询同样免受非 nil 空切片误传 `in` 的影响（现有正常调用方均传非空切片，行为完全不变）。

### 2.2 Storage 层：`CountEntityList` 实现与默认 `OrderBy`

`model/entity/entity.go` 的 `EntityStorager` 接口新增：

```go
CountEntityList(ctx context.Context, filter *EntityFilter) (int64, error)
```

`storage/rdb/entity/entity.go`：

1. 把 `EntityIDs` 映射改为仅 `len(filter.EntityIDs) > 0` 时写入 `param.EntityIDs`（`hasCondition` 保持 `len(filter.EntityIDs) > 0` 判断不变）。这样 `param` 的过滤条件与列表严格同源。
2. 新增 `CountEntityList`：

```go
func (s *EntityStorager) CountEntityList(ctx context.Context, filter *entity.EntityFilter) (int64, error) {
	dbCtx, err := s.dbCtxFactory(ctx)
	if err != nil {
		return 0, err
	}
	var countFilter entity.EntityFilter
	if filter != nil {
		countFilter = *filter
	}
	countFilter.Page = nil
	countFilter.PageSize = nil
	return dao.TEntityCount(dbCtx, entityFilterToParam(&countFilter))
}
```

注意：`entityFilterToParam` 在无过滤条件（如全表 count `filter` 仅 `ProductName` 无——Entity 无 `ProductName` 字段，纯空 filter 或只有分页字段）时返回 `nil`，`TEntityCount` 已正确处理 `where=nil`（`SELECT count(*) FROM entities` 全表计数）；当 `countFilter` 只有非空过滤条件时返回带 WHERE 的 param，`TEntityCount` 剥离 `Limit/OrderBy` 后生成 `WHERE` + `count(*)`。

3. `FetchEntityList` 补默认稳定排序（仅列表查询路径）：

```go
where := entityFilterToParam(filter)
if where == nil {
	where = &dao.TEntityParam{}
}
if where.OrderBy == nil {
	where.OrderBy = lib.PString("id ASC")
}
list, err := dao.TEntityList(dbCtx, where)
```

`entityFilterToParam` 主体不设默认 `OrderBy`，因此 `UpdateEntity`/`DeleteEntity` 调用 `entityFilterToParam` 的返回值完全不受影响；`CountEntityList` 的 `TEntityCount` 也会把 `OrderBy` 剥掉（这里 `CountEntityList` 直接调 `entityFilterToParam` 本来就不带 `OrderBy`，双保险）。

### 2.3 Manager 层：`EntityManager.CountEntityList`

`model/entity/entity_manager.go` 新增（不放进 `AtomExecute`，不调关联 storager、不碰 `quotaCache`）：

```go
// CountEntityList returns the number of entities matching filter, ignoring pagination
// and without populating associated configs or quota balances.
func (m *EntityManager) CountEntityList(ctx context.Context, filter *EntityFilter) (int64, error) {
	return m.storager.CountEntityList(ctx, filter)
}
```

`EntityManager` 是具体结构体（`container.EntityManager` 静态类型为 `*entity.EntityManager`），新增公开方法**不引起任何 Manager 接口或外部 mock 变化**；只有 `EntityStorager` 接口新增方法需要补 §5.2 所列的 9 处 fake。

### 2.4 四处 endpoint 接线

#### A. `endpoints/openapi_v1/entity/list.go`

保持 `OptionalPagination`、`Page`/`PageSize` 回填、`type`/`parent_id` 空串归一、`list == nil` 转空切片等代码全部不动，只把 `if paginated { ... }` 分支里的第二次 `FetchEntityList` 替换为：

```go
total := len(list)
if paginated {
	total64, err := container.EntityManager.CountEntityList(req.Context(), filter)
	if err != nil {
		return nil, err
	}
	total = int(total64)
} else if total > 0 {
	pageSize = total
}
```

`filter` 在此包含 `Page`/`PageSize`，storage `CountEntityList` 已复制清空，因此 `total` 统计的是同一过滤条件下的全集；`Pagination.Total` 字段类型保持 `int` 不变。

#### B. `endpoints/openapi_v1/entity/delete.go`（子节点检查）

将 `:55-59` 的 `FetchEntityList` 块替换为：

```go
childCount, err := container.EntityManager.CountEntityList(req.Context(), &entity.EntityFilter{
	ParentID: deleteReq.EntityID,
})
if err != nil {
	return nil, err
}
if childCount > 0 {
	return nil, xerror.WrapConflictErrorWithMsg("entity has children, cannot delete")
}
```

紧随其后的 API-Key 挂载 `CountAPIKeyList` 检查保持原样。外部 409 文案与判断优先级（先查子节点再查挂载 Key）完全不变。

#### C. `endpoints/openapi_v1/entity_type/delete.go`（类型引用检查）

将 `:60-67` 替换为：

```go
refCount, err := container.EntityManager.CountEntityList(req.Context(), &entity.EntityFilter{
	Type: delReq.TypeName,
})
if err != nil {
	return nil, err
}
if refCount > 0 {
	return nil, xerror.WrapConflictErrorWithMsg("cannot delete entity type with associated entities")
}
```

外部 409 文案与行为不变。

#### D. `endpoints/openapi_v1/entity/create.go`（同名冲突检查）

将 `:77-82` 替换为：

```go
existingCount, err := container.EntityManager.CountEntityList(req.Context(), &entity.EntityFilter{
	Type: param.Type,
	Name: param.Name,
})
if err != nil {
	return nil, err
}
if existingCount > 0 {
	return nil, xerror.WrapDuplicateData("entity")
}
```

`Name` 精确匹配语义不变，`WrapDuplicateData("entity")` 错误码与文案逐字不变（既有测试断言不受影响）。位置在父级校验之后、`EntityID` 生成之前，顺序不变。

## 3. `EntityManager.FetchEntityList` 关联批量预加载

### 3.1 为什么复用窄接口断言而不改 `shared` 大接口

- `m.quotaPlanStorager`、`m.rateLimitPolicyStorager`、`m.routeRulesStorager` 字段静态类型分别是 `shared.QuotaPlanStorager`、`shared.RateLimitPolicyStorager`、`shared.RouteRulesStorager`。直接往这三个 `shared` 接口加批量方法会迫使 `model/api_key`、测试 fake 等多个无关包的 mock 改签名。
- #337 已实现的生产批量方法签名恰好可直接断言（已核对实现）：

```go
// model/entity/entity_manager.go（或同包新文件 entity_list_batch.go，带 License 头）
type quotaPlanBatchFetcher interface {
	FetchQuotaPlansByIDs(ctx context.Context, ids []int64) (map[int64]*shared.QuotaPlanParam, error)
}

type rateLimitPolicyBatchFetcher interface {
	FetchRateLimitPoliciesByIDs(ctx context.Context, ids []int64) (map[int64]*shared.RateLimitPolicyParam, error)
}

type routeRulesBatchFetcher interface {
	FetchRouteRulesByIDs(ctx context.Context, ids []int64) (map[int64]*shared.RouteRulesParam, error)
}
```

生产 wiring（`components.go:321-328`）传入的 `quotaPlanStoragerAdapter`、`rateLimitPolicyStoragerAdapter`、`route_rules.RouteRulesStorager` **全部实现**对应方法，断言恒成功；加一个 wiring 单测（参照 `model/api_key/api_key_list_wiring_test.go`）固定这一事实，确保生产永不落入回退分支。旧单测 mock 未实现批量方法时走回退单查，因此旧 fake 的关联 mock 零改动。

### 3.2 `FetchEntityList` 接入与 `populateAssociatedDataBatch` 流程

`FetchEntityList` 内 `AtomExecute` 闭包从循环改为单次调用：

```go
err := m.txn.AtomExecute(ctx, func(ctx context.Context) error {
	var err error
	list, err = m.storager.FetchEntityList(ctx, filter)
	if err != nil {
		return err
	}
	return m.populateAssociatedDataBatch(ctx, list)
})
// 闭包后的 populateQuotaBalances(ctx, list) 及错误处理完全不变
```

`populateAssociatedDataBatch(ctx, list)` 结构：

1. **空列表短路**：`len(list) == 0` 直接返回 `nil`（不发任何关联查询，也不碰 `quotaCache`）。
2. **默认值初始化（`initEntityAssociatedDefaults(one)`）**——必须与单查 `populateAssociatedData:551-585` 逐行一致：
   - `one.QuotaPlan == nil` → `one.QuotaPlan = &shared.QuotaPlanParam{}`；
   - `one.RateLimitPolicy == nil` → `one.RateLimitPolicy = &shared.RateLimitPolicyParam{}`；
   - `one.RouteRules == nil` → `one.RouteRules = &shared.RouteRulesParam{}`；
   - `one.RouteRules.Enabled == nil` → `false` 指针；`one.RouteRules.Rules == nil` → 空切片 `[]*shared.AiRouteRuleParam{}`。
3. **收集去重非空外键 ID**：`QuotaPlanID`、`RateLimitPolicyID`、`RouteRulesID` 仅收集 `!= nil` 的 int64；按常量 `entityBatchInChunkSize = 500` 分块合并 map（无分页全量内部调用 N 很大时防御性分块）。
4. **分类型批量拉取或回退并回填**（严格按单查 §2.2 表的语义）：

**A. `QuotaPlan`**（仅当 `m.quotaPlanStorager != nil` 时进入，与单查条件一致）：
- 若 `m.quotaPlanStorager` 断言 `quotaPlanBatchFetcher` 成功：调分块批量查询（任一块 error 立即返回 error，fail-fast 与单查一致），对每个 `one.QuotaPlanID != nil`：
  - map 命中且 `p != nil`：`planCopy := *p; planCopy.Balance = nil; one.QuotaPlan = &planCopy`（**按值拷贝防共享指针被 `populateQuotaBalances` 原地覆盖**）；
  - map 未命中：设置 `one.QuotaPlan = nil`（与原单查 `quotaPlan == nil` 时 `one.QuotaPlan = quotaPlan` 赋 `nil` 完全一致）。
- 若断言失败（旧 mock）：对每个 `one.QuotaPlanID != nil` 循环调 `m.quotaPlanStorager.FetchQuotaPlan(ctx, *one.QuotaPlanID)`（error 返回 error），按原逻辑 `one.QuotaPlan = quotaPlan`（未命中即 nil）。

**B. `RateLimitPolicy`**（仅当 `m.rateLimitPolicyStorager != nil`）：
- 批量断言成功：对每个 `one.RateLimitPolicyID != nil`，map 命中且 `p != nil` → `one.RateLimitPolicy = p`（`RateLimitPolicy` 无 `Balance` 原地写，共享 map 指针安全；如追求零共享也可同样值拷贝，成本极低推荐值拷贝）；map 未命中 → `one.RateLimitPolicy = nil`。
- 回退：逐条 `FetchRateLimitPolicy` 后 `one.RateLimitPolicy = rateLimitPolicy`。

**C. `RouteRules`**（仅当 `m.routeRulesStorager != nil`）：
- 批量断言成功：对每个 `one.RouteRulesID != nil`，**仅当** map 命中且 `r != nil` 时才赋 `one.RouteRules = r`；未命中**保持**第 2 步的默认占位对象（与原单查 `if routeRules != nil { one.RouteRules = routeRules }` 完全一致）。
- 回退：逐条 `FetchRouteRulesByID` 后仅非 nil 才赋。
- 补充核对：`routeRulesDataToParam` 在单查与批量 `FetchRouteRulesByIDs` 中均已使用（#337 已复用同一转换函数），因此命中行字段（含 `ID`、`Enabled` 及 `Rules` JSON 解析结果）与单查逐字节一致。

> 为降低 3 段回退重复代码，可以把「单条 QueryPlan / RateLimitPolicy / RouteRules 单查赋值」抽成 3 个小私有函数供单查 `populateAssociatedData` 与回退分支共用（原单查行为逐字保留在共用函数里），保证单查与回退永不漂移。`FetchEntity`（详情）继续调 `populateAssociatedData`，主列表路径调 `populateAssociatedDataBatch`，两者共用底层默认初始化与单条回退小函数。

### 3.3 gendry `IN` 与批量 DAO 约束回顾（已就绪无需新写）

- `FetchQuotaPlansByIDs` / `FetchRateLimitPoliciesByIDs` / `FetchRouteRulesByIDs` 在 #337 中已分别用 `TQuotaPlanParam{IDs: ids}`、`TRateLimitPolicyParam{IDs: ids}`、`TRouteRulesParam{IDs: ids}` 构造独立 param（不带单值 `ID`，避免 `id = ? AND id IN (...)` 矛盾），且入口已做 `len(ids) == 0` 短路。
- 本项目 `api_key` 在 #337 已验证这三条批量链路在 SQLite 与 MySQL 下均正常；Entity 只是换了一个 Manager 去调用它们。

## 4. 索引、SQL 形态与性能预算

无需修改 `db_ddl.sql` / `db_ddl_sqlite.sql`：

| 查询 | WHERE 与索引依据 |
|---|---|
| `entities` 分页列表 `ORDER BY id ASC LIMIT ...` | `entity_id` 有 `uk_entity_id`，`name` 有 `uk_name`，`parent_id`/`type`/`quota_plan_id`/`route_rules_id` 均有单列索引（`db_ddl.sql:405-412`）；`id` 为自增主键（注意 `entities` 主键列名是 `id`，不同于 `api_keys` 的 `inner_id`），主键排序无 filesort 成本 |
| `entities` `SELECT count(*)` | 与列表完全相同的 `WHERE`，无 `LIMIT`/`ORDER BY`，纯计数扫描不返回行内容 |
| `quota_plans` / `rate_limit_policies` / `route_rules` 关联 `IN` | 均为表主键 `id` 上的 `IN`（最多 3 条，无分页全量调用按 500 分块后条数随 N/500 增长但为批量常量因子而非逐行查询） |
| 存在性检查 `COUNT(*)`（子节点 `ParentID`、类型 `Type`、重名 `Type+Name`） | `parent_id` 走 `idx_parent_id`；`type` 走 `idx_type`；`Type+Name` 走 `idx_type` 或 `uk_name`（`name` 有唯一索引 `uk_name`，直接 `name = ?` 精确命中极快），只返回一个数字 |

预算对比见 `change-summary.md` §6：显式分页 SQL 从最多 `2 + 3(N+P)` 降为最多 **5 条常数 SQL**；删除/重名检查降为 **1 条 `COUNT(*)` SQL、0 次 Redis**。

## 5. 测试方案

### 5.1 单元测试

#### A. 9 处既有 `EntityStorager` fake 补 `CountEntityList`

按 `change-summary.md` §5.2 清单补方法：
- 回调式 fake（如 `model/entity/mocks_test.go`）增加 `countEntityListFn func(ctx context.Context, filter *EntityFilter) (int64, error)` 字段，nil 时回退调用 `FetchEntityList` 模拟结果 `len` 或直接返回 0（视该包既有风格，建议 nil 回退为按既有 fake 的 `FetchEntityList` 过滤逻辑长度或 `countEntityListFn` 显式指定，避免旧用例意外报错）；
- `entity/delete_test.go` 的 `fakeDeleteEntityStorager`：按 `ParentID`（以及已有 `FetchEntityList` 支持的过滤键）过滤其内存切片长度返回，保证「有子节点 409、无子节点进入下一步挂载检查/删除」用例继续验证真实语义；
- `entity_type/delete_test.go` 的 `fakeDeleteRefEntityStorager`：按 `Type` 过滤其内存切片计数，保证「类型被引用 409、未引用可删」断言继续有效；
- 3 处 InnerAPI `export_test.go` 的 fake：提供固定或按切片计数的简单实现即可。

#### B. `model/entity` 新增批量预加载单测（如 `entity_list_batch_test.go`）

1. **批量与单查逐字节等价（核心锁）**：
   - 构造覆盖全矩阵的 Entity 列表：全 3 类外键非 nil 且存在、部分外键为 nil、外键非 nil 但关联表**无对应记录（悬空 ID → `QuotaPlan`/`RateLimitPolicy` 应为 nil、`RouteRules` 应为默认占位）**、多个 Entity 共享同一个 `QuotaPlanID`（模拟指针隔离场景）、空 `list`；
   - 一组用旧单查逻辑 `populateAssociatedData` 构造期望（关掉批量断言用不支持批量的 fake 或直接逐条调 `populateAssociatedData`），另一组用支持批量的计数 fake 调 `FetchAPIKeyList` 对应的 `EntityManager.FetchEntityList`；
   - 断言：① 3 类批量方法调用次数均为 **1**（小列表，ID 已去重且 3 类各合并为一次批量调用），3 类**单查方法调用次数均为 0**；② `json.Marshal` 结果逐字节/深度相等（`quota_plan` 键在 `nil` 时省略、`route_rules` 默认 `{enabled:false, rules:[]}` 等完全一致）。
2. **共享 `QuotaPlan` 余额隔离测试**：
   - 两个不同 `EntityID`（如 `e-1`、`e-2`）指向同一个 `QuotaPlanID`（plan `Quota=100` 非无限），fake `BatchGetRemaining` 对两个 `EntityID` 返回不同剩余量（如 80 与 30）；
   - 断言两个 `one.QuotaPlan` 指针不同，`Balance.Remaining` 分别为 80 与 30，`Used` 分别为 20 与 70 互不覆盖（`fillQuotaBalance` 口径沿用现有函数）。
3. **批量错误 fail-fast 与 Redis 降级**：
   - 任一批量 `Fetch*ByIDs` 返回 error → `FetchEntityList` 返回 error；
   - `BatchGetRemaining` 返回 error → `FetchEntityList` **不返回 error**（仅 Warn 降级）且返回 Entity 主数据与关联结构（锁死现有降级行为）。
4. **ID 去重、分块与 `EntityIDs` 过滤**：
   - 构造 >500（如 600 个不同 `QuotaPlanID` 或 `RouteRulesID`）验证分块（2 次调用）且 map 合并完整；空 ID 集合/全 nil 外键时批量方法 0 调用；
   - `CountEntityList` Manager 透传 filter（包括 `Page` 非 nil 时原样传给 storager 由 storage 清分页）返回 count/error，且不调用任何关联 storager 与 `quotaCache`。
5. **回退分支覆盖**：显式传入不支持批量接口的单查 fake（现有 `fakeSharedQuotaPlanStorager` 等），确认 `FetchEntityList` 走回退且输出与批量路径一致（保证旧测试全部通过，同时覆盖率覆盖回退分支）。
6. **生产 wiring 断言测试（仿 `api_key_list_wiring_test.go`）**：用真实的 `quota.NewQuotaPlanStoragerAdapter`、`rate_limit_policy.NewRateLimitPolicyStoragerAdapter`（或编译期接口断言测试）验证它们满足 `quotaPlanBatchFetcher`/`rateLimitPolicyBatchFetcher`，`*route_rules.RouteRulesStorager` 满足 `routeRulesBatchFetcher`；并用 spy 底层 storager 确认走批量路径而非回退。

#### C. Storage / DAO 单测（SQLite 实库 + sqlmock）

- `storage/rdb/entity`（新增 SQLite 测试或扩展包内测试文件）：
  - `CountEntityList` 传入带 `Page=2, PageSize=5` 及 `Type`/`ParentID`/`Name`/`EntityIDs` 组合过滤时返回匹配总数而非 5；无过滤时返回全表行数；`EntityIDs` 非 nil 空切片不报错且结果等价未传（或按语义为 0——`EntityIDs` 空切片清空后忽略条件，与 `FetchEntityList` 修复后一致，单测锁定两条路径一致）；
  - `FetchEntityList` 生成的 SQL 带 `ORDER BY id ASC`（分页与无参两种），而 `UpdateEntity`/`DeleteEntity` 的 WHERE 不带多余 `OrderBy`；
  - `TEntityCount` 的 `sql_access` 指标增量为 1（仿 #337 `countAccessSQLMetric` 测试方法），确保 `TAPIKeyCount` 同级的监控指标能力。

#### D. Endpoint 单测（`entity`、`entity_type` 包）

- `entity/delete_test.go`：补断言挂载子节点 fake 的 `FetchEntityList` 未被调用而 `CountEntityList` 被调用（计数断言）；`entity_type/delete_test.go` 同理；`create` 的同名冲突测试验证 `CountEntityList` 收到 `Type`+`Name` 且返回 `WrapDuplicateData` 相同错误。
- `entity` 列表 endpoint 单测（如无现有 `list_test.go` 则新建带 License 头文件）：
  - 无参调用：验证 `FetchEntityList` 收到 `Page=nil, PageSize=nil`，`CountEntityList` **调用 0 次**，返回 `page=1, page_size=total`；
  - 显式分页调用：验证 `FetchEntityList` 与 `CountEntityList` 各调用 1 次，`total` 用 count 返回值（即使 fake `list` 长度只有 1 而 count=57 也正确输出 `total=57`），`page`/`page_size` clamp 行为不变；
  - 空列表时 `list` JSON 为 `[]` 而非 `null`。

### 5.2 集成测试（`test/integration/tests/entity/...` 及性能计数）

在 Phase 6 按 `ai-gateway-api-integration-test-design` skill 先补 `test/integration/tests/entity/design.md`（列表章节）与 `test/integration/tests/entity_type/design.md`（删除章节）详细设计（两个文件均已核实存在，编号在各自场景总览表顺延登记），建议覆盖：

1. **分页与无参全量契约及 `total` 一致性**（在独立 Entity-Type 下创建跨 2 页的 Entity，含父子关系、不同类型关联）：
   - 显式分页拉完所有页：`total` 恒定等于过滤后总数、各页 ID 合并 `ElementsMatch` 等于期望全集；
   - 无参 `GET /entities`：仍返回全部，`page=1, page_size=total, total=N`，`list` 元素含 `quota_plan.balance`；
   - `name` 精确过滤、`type`/`parent_id` 过滤组合下 `total` 与列表一致；非法分页值（`page=0&page_size=101`）clamp 行为不变。
2. **关联批量预加载结果与详情一致 + 悬空/缺失关联兼容**：
   - 创建带非默认 `quota_plan`（含余额）、非空 `rate_limit_policy`（TPM/RPM）、非空 `route_rules` 的 Entity，验证列表元素与详情 `GET /entities/{id}` 对应字段一致且列表含正确实时 `balance`；
   - 用 `OpenDB` 构造或验证无外键 Entity 的默认对象形态符合契约。
3. **删除与重名的 409/冲突回归 + 回读零变更**：
   - 子节点存在时删除父 Entity 返回 409 且 Entity 回读不变（现有 `E` 系列用例回归 + 确认新 count 路径）；
   - Entity-Type 被引用删除返回 409；同名 `POST /entities` 返回既有重复冲突码且库中实体数不变。
4. **SQL 条数常数级性能锁（独立实例 + 监控 `sql_access` 指标，无墙钟断言）**：
   - 仿 #337 `AK-2-012` 起独立带监控实例（`StartServerWithMonitorAuto`），建 25 个带全 3 类关联（`QuotaPlan` 非无限、`rate_limit_policy` 非空、`route_rules` 非空）的 Entity，预热后连续请求 5 次显式分页列表 `page=1&page_size=20` 与 `page=1&page_size=1`：
     - `entities` 非 `count(*)` SELECT 增量 = **5**（每次请求恰好 1 条分页 SELECT，证明**不再出现第二次全量查询**）；
     - `entities` `count(*)` 增量 = **5**；
     - `quota_plans`/`rate_limit_policies`/`route_rules` 含 `in(` 的 SELECT 增量各 **≤5**（当页大小为 1 且命中行外键齐全时即 =5；为了消除「`page_size=1` 恰好命中无外键行」的不确定性，选择外键全部非空的 fixture 页或在同一 fixture 上对比两组增量完全相等：断言每组增量均为固定常数且 `page_size=1` 与 `page_size=20` 增量相等，无 `in(` 单查 SQL 增量 = **0**）；
   - 无筛选/无参全量请求 SQL 增量亦验证为 1 条列表 SELECT + 至多 3 条 `IN`（而非 `3N` 单查）。内存在 SQL 模板归一后的 `IN(intercept)` 计数上断言 `IN` 批量查询占比，不给单查漏网空间（可明确断言非 `in(` 的关联表单条查询增量 = 0）。
5. **回归既有相关集成包（Phase 9）**：`./tests/entity/...`、`./tests/entity_type/...`（目录均已核实存在）、`./tests/api_key/...`（Entity 下拉/挂载相关）、`./tests/innerapi/...` 中依赖 Entity 导出的包（覆盖 `mod_api_key` 及 AI 路由/配额相关导出包），以及配额同步相关测试（`model/quota` 的 `balance_sync` 有单测覆盖，集成层面跑相关 quota 包）。SQLite 与 MySQL 双后端验证。

## 6. 备选方案评估

| 方案 | 做法 | 结论 |
|---|---|---|
| A（采纳） | 复用 #337 批量 adapter 做 `EntityManager` 批量预加载（窄接口断言 + 回退）+ 新增 `CountEntityList` 取代全量 count 与 3 处存在性全量检查 + 默认 `id ASC` | 对外契约 0 变化，零表结构/索引改动，不改任何 `shared` 大接口与关联 fake，生产 3 类批量实现已就绪，改动小风险低 |
| B | 同时把 `EntityList.vue` 改成服务端分页 + 服务端筛选排序 | 无收益（当前前端全量本地搜索本来就是全表正确结果），且破坏无参全量下游依赖、需额外处理 `level` 计算与父级下拉加载，明确否决 |
| C | 列表不展开关联（只查 `entities` 表），让前端逐行调详情 | 破坏响应契约与 `EntityList` 配额列展示，且把 N+1 推给前端更糟，否决 |
| D | 把 `CountEntityList` 做成 `model/entity` 本地窄接口类型断言而不加进 `EntityStorager` 接口 | 可避免补 9 处 fake，但 `CountEntityList` 是核心存储能力且未来其他域（如配额、类型检查）会复用；显式加入接口更规范，补 9 处 3~5 行 fake 成本可控（已在清单中全部定位），采用加进接口 |
| E | `EntityManager.FetchEntity` 详情单查也强制改走批量 `IN` | 详情只查 1 行用 `IN` 无收益且改变详情测试 mock 调用行为，保持详情单查不动更稳 |

## 7. 验证步骤与命令（实施时）

```bash
cd ai-gateway-api
gofmt -l <改动文件>
go build ./...
go vet ./model/entity/ ./storage/rdb/entity/ ./endpoints/openapi_v1/entity/ ./endpoints/openapi_v1/entity_type/
go test ./model/entity/ ./model/imods/ ./model/quota/ ./model/rate_limit_policy/ \
  ./storage/rdb/entity/ ./storage/rdb/internal/dao/ \
  ./endpoints/openapi_v1/entity/ ./endpoints/openapi_v1/entity_type/ \
  ./endpoints/innerapi_v1/ai_route/ ./endpoints/innerapi_v1/mod_api_key/ ./endpoints/innerapi_v1/rate_limit_policy/ -count=1

# 覆盖率门禁（无 make 时用等价命令）
go test ./model/... -coverprofile=model_coverage.out
go tool cover -func=model_coverage.out | tail -n 1   # 确认 >= 70% 后删除临时文件

# 全量单测与集成测试（先重建二进制）
go test ./... -count=1 -timeout 300s -p 1
go build -o ai-gateway-api.exe .
cd test/integration
AIAPI_FORCE_SQLITE=1 go test -count=1 -timeout 600s -p 1 ./tests/entity/... ./tests/api_key/... ./tests/schema/...
# MySQL 本机环境补充（验证通过后才记录）：
AIAPI_MYSQL_DSN='root@tcp(127.0.0.1:3307)/' go test -count=1 -timeout 600s -p 1 ./tests/entity/... ./tests/api_key/...
```

## 8. 数据面、导出与兼容性说明

- **无 BFE / Conf Agent 影响**：`/entities` 为 OpenAPI 管理面查询接口，不直接参与 BFE 数据面配置格式；InnerAPI 导出器（`model/imods`）直接通过存储层接口 `entity.EntityStorager.FetchEntityList` 查询（不经过 `EntityManager`），本次存储层该方法未改关联单查展开逻辑、仅在 `OrderBy` 为空时补默认 `id ASC` 排序，返回的 `EntityParam` 字段保持一致，需用既有 InnerAPI 导出集成测试验证导出结果不变。
- **向后兼容**：老调用方无参请求继续拿到全量列表与 `page=1, page_size=total`；显式分页调用方 `total` 数值口径不变；`name` 精确匹配不变；分页非法值继续 clamp 不报错。

## 9. 实施与验证记录

### 9.1 落地范围与偏差记录

- **实际代码改动与方案一致**：
  - DAO 与存储层：新增 `dao.TEntityCount`（`COUNT(*)`，剥离 `Limit`/`OrderBy`）与 `EntityStorager.CountEntityList`；`FetchEntityList` 在 `OrderBy` 为空时补默认 `id ASC`（注意 `entities` 自增主键列名为 `id`，区别于 `api_keys.inner_id`）。
  - 模型层：新增 `model/entity/entity_list_batch.go`（`populateAssociatedDataBatch` 及窄接口断言），`EntityManager.FetchEntityList` 在事务内改为批量预加载 `QuotaPlan`/`RateLimitPolicy`/`RouteRules` 关联（复用 #337 批量接口，不支持批量时回退单查；未命中语义与原单查一致），`FetchEntity` 详情单查路径不变；配额实时 `balance` 仍在事务外批量读取。
  - Endpoint 层：`entity/list.go` 显式分页 `total` 改用 `CountEntityList`（无参/空串全量仍按 `len(list)` 给 `total` 与 `page_size`）；`entity/delete.go` 子节点检查、`entity_type/delete.go` 引用检查、`entity/create.go` 重名检查三处存在性判断改用 `CountEntityList`。
- **Phase 7 抓出并修复的既有真实 bug**：`entity/list.go` 与 `entity_type/list.go` 在 `OptionalPagination` 返回 `paginated=false`（`?page=&page_size=` 空串）时漏写 `else` 清空 `BindForm` 绑定的非 nil `0` 指针，导致拼出 `LIMIT 0,0` 返回空列表、违反「空串按未传处理」合同。已在两处补 `else { filter.Page = nil; filter.PageSize = nil }`（全局仅此两处调用 `OptionalPagination`），并补单测与 `ET-2-007` 集成回归。`entity_type` 列表自身的 `total` 二次查询逻辑不在本次范围内，未改动。
- **文档对齐修正**：`entities.md` 与 `00-common.md` 原「`quota_plan` 不含 `balance`」表述滞后于代码实现，已更正为含 `balance`（创建/列表/详情/PUT/PATCH 均返回）；集成测试 `design.md` 中 `E-2-001` 旧断言「`balance` 不存在」更正为「存在」。
- **Phase 8 schema 处理**：产品响应字段未变；将 `test/integration/tests/schema/openapi/entity.go` 的 `quota_plan.Nested` 由 `QuotaPlanWithoutBalanceSchema` 更正为已有的 `QuotaPlanWithBalanceSchema`（全部 5 个消费方均返回 `balance`），未改 `QuotaPlanWithoutBalanceSchema` 本体。
- **Step 6（`details/` 文档判断）**：不新增 `details/` 文档。本次复用的是 #337 已沉淀的「`COUNT(*)` + 关联批量预加载」通用范式，且模型层、存储层、接口层、数据库层四份 `sys-design` 文档已直接写明 `CountEntityList`、默认排序与批量预加载语义，无额外跨层新机制需要独立专篇。

### 9.2 验证结果汇总（均直接取 `go test` 退出码）

| 验证项 | 命令 / 范围 | 结果 |
| --- | --- | --- |
| 单元回归与覆盖率 | `./model/... ./lib/... ./endpoints/... ./storage/...` | exit 0；`model/` 语句覆盖率 **86.1% ≥ 70%** |
| 全仓单测 | `go test -count=1 -timeout 300s -p 1 ./...` | exit 0，0 FAIL |
| Phase 7 模块集成 | SQLite / MySQL 下 `./tests/entity/...` + `./tests/entity_type/...`（各 15 包） | 双后端全 `ok`（exit 0） |
| 性能 SQL 计数锁 `TestEntityListSQLPerfCounts` | SQLite / MySQL 下各 `-count=3` | 全部 PASS（exit 0）；分页每次仅 1 分页 SELECT + 1 COUNT(*) + 3 类关联各 1 IN、0 单查，无参全量 0 COUNT |
| Phase 8 schema 测试 | SQLite `./tests/schema/...`；MySQL `openapi` + `innerapi` | 全部 `ok`（exit 0） |
| Phase 9 SQLite 集成回归 | `entity`/`entity_type`/`api_key`/`innerapi/mod_api_key`/`innerapi/ai_route`/`innerapi/epp_data`/`quota_period_reset`/`export_encryption`/`auth/readonly_admin` | **31 包全 `ok`（exit 0）** |
| Phase 9 MySQL 集成回归 | `entity`/`entity_type`/`api_key`/`innerapi/mod_api_key`/`innerapi/ai_route` | **27 包全 `ok`（exit 0）**；`ai_gateway_it_%` 临时库残留 **0** |
| 隔离与清理 | `gofmt -l`、`ai-gateway-web` `git status`、临时文件 | 格式通过；前端 **0 改动**；临时日志/覆盖率文件已清理 |

### 9.3 优化前后 A/B 基准对比（10,000 个 Entity）

- **对照版本**：优化前 = `git worktree` 拉取的基线提交 `49979dc`（编译独立二进制）；优化后 = 当前工作区代码编译的独立二进制。
- **数据集**：每个后端独立新库，先通过 HTTP 创建 1 个 EntityType 和 50 个各带完整 `quota_plan`/`rate_limit_policy`/`route_rules` 的模板 Entity（保证关联 JSON 格式真实合法），再 SQL 批量插入其余 9,950 个 Entity 循环复用这 50 组非空外键，共 **10,000 个 Entity、全部三个外键非空**。
- **测试方法**：用 `testutil.StartServerWithMonitorAuto` 分别启动优化前/后二进制（共享测试配置：`MaxOpenConns=5`、`SkipTokenValidate=true`、`RecordSQL=false`、开启监控端口），对同一实例按顺序执行场景；每场景先预热（分页 1~2 次、无参 1 次）再串行测量（并发度 1，分页 `N=10`、无参全量 `N=5`），客户端 `http.Client` 无超时限制，计时覆盖发请求到读完全部响应体（客户端 JSON 解析不计入耗时）。同时抓取 Prometheus `/monitor/metrics` 的 `sql_access`（SQL 条数）与 `sql_cost`（驱动内 SQL 执行累计毫秒）计算每请求差值。每个响应均校验 `ErrNum=200`、`pagination.total=10000` 且列表条数符合预期。
- **注意口径**：表中「核心 SQL 分布」按 SQL 模板分类精确计数，不受后台任务影响；「总 SQL/请求」为全部 `sql_access` 求和，无参全量优化后因窗口约 200ms 内偶有少量后台轮询 SQL 而约为 7.2~7.4（核心 SQL 恰好为 `1 实体 SELECT + 0 COUNT + 3 IN = 4`）。`sql_cost` 仅统计驱动内查询执行耗时，不含应用层 3 万次结果集扫描/反序列化、Prometheus 指标标签处理和事务开销，因此基线的 `sql_cost` 远低于端到端墙钟耗时。
- **结论**：优化后三种场景端到端延迟全部大幅降低，其中优化收益最显著的显式分页从「秒级/十几秒级」降到「毫秒级」，核心原因是消除了分页请求为算 `total` 额外发起的 10,000 行全量拉取（含 30,000 次关联单查），同时消除了当前页的逐行关联单查。临时 worktree、测试目录、临时二进制与结果文件均已清理，根目录 `ai-gateway-api.exe` 已恢复为优化后构建。

**SQLite 后端结果**（8 核机器，串行请求）：

| 场景 | 平均延迟（前 → 后） | P50 / P95 延迟（前 → 后） | 加速倍数（按均值） | 串行吞吐（前 → 后） | 响应体大小（前 → 后） |
| --- | --- | --- | --- | --- | --- |
| 浅分页 `page=1&page_size=20` | 1,858.00 ms → **4.49 ms** | 1,849.4 / 1,897.9 ms → 4.34 / 5.68 ms | **约 413.5×** | 0.54 → 222.53 req/s | 15,155 → 15,154 B |
| 深分页 `page=450&page_size=20` | 2,502.52 ms → **5.44 ms** | 2,590.2 / 3,191.1 ms → 5.07 / 7.11 ms | **约 459.9×** | 0.40 → 183.76 req/s | 15,404 → 15,404 B（完全一致） |
| 无参全量 `GET /entities` | 2,367.52 ms → **287.61 ms** | 2,334.6 / 2,640.1 ms → 304.17 / 330.98 ms | **约 8.2×** | 0.42 → 3.48 req/s | 7.65 MB → 7.65 MB |

SQLite 核心 SQL 每请求次数（前 → 后）：

| 场景 | 总 SQL 条数（参考） | `entities` SELECT | `COUNT(*)` | 关联单查（3 类表合计） | 关联批量 `IN` |
| --- | --- | --- | --- | --- | --- |
| 浅分页 | 30,077.3 → 5.0 | 2 → 1 | 0 → 1 | **30,060 → 0** | 0 → 3 |
| 深分页 | 30,082.0 → 5.0 | 2 → 1 | 0 → 1 | **30,060 → 0** | 0 → 3 |
| 无参全量 | 30,020.4 → 7.2 | 1 → 1 | 0 → 0 | **30,000 → 0** | 0 → 3 |

**MySQL 后端结果**（`127.0.0.1:3307` MySQL 8.4，8 核机器，串行请求）：

| 场景 | 平均延迟（前 → 后） | P50 / P95 延迟（前 → 后） | 加速倍数（按均值） | 串行吞吐（前 → 后） | 响应体大小（前 → 后） |
| --- | --- | --- | --- | --- | --- |
| 浅分页 `page=1&page_size=20` | 16,785.02 ms → **6.60 ms** | 16,293.3 / 20,015.5 ms → 6.37 / 8.39 ms | **约 2,543.5×** | 0.06 → 151.53 req/s | 14,895 B → 14,895 B（逐字节一致） |
| 深分页 `page=450&page_size=20` | 14,879.38 ms → **12.38 ms** | 14,372.8 / 16,573.6 ms → 12.48 / 13.65 ms | **约 1,202.0×** | 0.07 → 80.78 req/s | 15,146 B → 15,146 B（逐字节一致） |
| 无参全量 `GET /entities` | 15,333.87 ms → **192.98 ms** | 14,656.5 / 17,491.6 ms → 196.66 / 212.75 ms | **约 79.5×** | 0.07 → 5.18 req/s | 7,519,498 B → 7,519,498 B（逐字节一致） |

MySQL 核心 SQL 每请求次数与 `sql_cost`（前 → 后）：

| 场景 | 总 SQL 条数（参考） | `entities` SELECT | `COUNT(*)` | 关联单查 | 关联批量 `IN` | 驱动内 SQL 累计耗时/请求 |
| --- | --- | --- | --- | --- | --- | --- |
| 浅分页 | 30,196.7 → 5.0 | 2 → 1 | 0 → 1 | **30,060 → 0** | 0 → 3 | 1,098.9 ms → 1.3 ms |
| 深分页 | 30,181.5 → 5.0 | 2 → 1 | 0 → 1 | **30,060 → 0** | 0 → 3 | 425.6 ms → 6.1 ms |
| 无参全量 | 30,126.0 → 7.4 | 1 → 1 | 0 → 0 | **30,000 → 0** | 0 → 3 | 517.2 ms → 17.4 ms |

> 基线浅分页 SQL 分布的精确解释：当前页 20 行 × 3 类关联 = 60 次单查；为算 `total` 二次无参全量拉取 10,000 行 × 3 = 30,000 次单查；合计 30,060 次关联单查 + 2 次 `entities` SELECT。优化后固定为 1 次分页 SELECT + 1 次 `COUNT(*)` + 3 次批量 `IN`，与数据总量解耦。无参全量优化后剩余约 287 ms（SQLite）/ 193 ms（MySQL）主要是 10,000 个 Entity 及其关联对象装配、实时余额填充和约 7.5 MB JSON 序列化传输的成本，SQL 访问已降为常数级。
