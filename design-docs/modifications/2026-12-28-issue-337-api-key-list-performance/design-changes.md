# 设计变更：#337 API Key 列表批量预加载与 COUNT(*) 分页计数

## 1. 总体数据流

### 1.1 修复前（`endpoints/openapi_v1/api_key/list.go:57-140`）

```text
ListAction
 ├─ FetchAPIKeyList(page, pageSize)                  [事务 1 开始]
 │   ├─ storager.FetchAPIKeyList + LIMIT              1 SQL，解密 P 行
 │   └─ for each of P keys: populateAssociatedData   最多 4P 次单条 SELECT
 │                                                  [事务 1 提交]
 │   └─ populateQuotaBalances(P)                     U 次 BatchGetRemaining(MGET)
 ├─ newResponse(list)
 │   └─ for each of P keys: GetRemainingQuota        最多 P 次单 key GET，覆盖写 RemainingQuota
 └─ FetchAPIKeyList(Page=nil, PageSize=nil)          [事务 2 开始]
     ├─ storager.FetchAPIKeyList (无 LIMIT)           1 SQL，解密全部 N 行
     └─ for each of N keys: populateAssociatedData   最多 4N 次单条 SELECT
                                                    [事务 2 提交]
     └─ populateQuotaBalances(N)                     U 次 BatchGetRemaining(MGET，结果直接丢弃)
     └─ total = len(allList)
```

### 1.2 修复后

```text
ListAction
 ├─ FetchAPIKeyList(filter with Page/PageSize)       [原事务内执行]
 │   ├─ storager.FetchAPIKeyList + LIMIT              1 SQL，仅解密 P 行
 │   └─ populateAssociatedDataBatch(list)             最多 4 条 IN 查询（去重 ID，空集合跳过，主键/唯一索引）
 │                                                  [事务提交，保持行与关联快照一致]
 │   └─ populateQuotaBalances(list)（不变）           U 次 BatchGetRemaining(MGET)，失败仅 Warn
 ├─ newResponse(ctx, list)                            0 SQL / 0 Redis；仅只读角色 xmask.Secret 脱敏
 └─ CountAPIKeyList(filter)                          1 SQL：SELECT count(*) FROM api_keys WHERE <同过滤条件>
                                                     无 LIMIT、不开事务、不查关联、不读 Redis
```

事务边界说明：批量关联查询继续放在 `FetchAPIKeyList` 原有的 `txn.AtomExecute` 内，保留「当前页 key 与其关联对象读取自同一事务快照」的既有语义；`COUNT(*)` 是单条聚合语句，单独执行无需显式事务。`populateQuotaBalances` 仍在事务提交后执行，不占数据库连接等待 Redis。

## 2. `total`：从全量物化改为 `COUNT(*)`

### 2.1 DAO 层：`TAPIKeyCount`

文件：`storage/rdb/internal/dao/table_api_keys.go`

仿照 `TProviderCount`（`table_providers.go:149-178`）实现，但**显式剥离 `Limit` 与 `OrderBy`**，防止调用方传入带分页的 `TAPIKeyParam` 时拼出 `SELECT count(*) ... LIMIT ...` 或多余排序：

```go
func TAPIKeyCount(dbCtx lib.DBContexter, where *TAPIKeyParam) (int64, error) {
	var whereParam TAPIKeyParam
	if where != nil {
		whereParam = *where
	}
	whereParam.Limit = nil
	whereParam.OrderBy = nil
	whereMap := internal.Struct2Where(&whereParam)
	if len(whereMap) == 0 {
		whereMap = nil
	}

	build := internal.NewSelectBuilder(tAPIKeyTableName, whereMap, []string{"count(*)"})
	sql, args, err := build.Compile()
	if err != nil {
		return 0, xerror.WrapDaoError(err)
	}

	rows, err := dbCtx.Execer().QueryContext(dbCtx, sql, args...)
	if err != nil {
		return 0, xerror.WrapDaoError(err)
	}
	defer rows.Close()

	var count int64
	if rows.Next() {
		if err := rows.Scan(&count); err != nil {
			return 0, xerror.WrapDaoError(err)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, xerror.WrapDaoError(err)
	}
	return count, nil
}
```

> 关于 `Struct2Where` 与 `_limit`：`struct2map`（`internal/builder.go:43-96`）不会主动剔除 `db:"_limit"`，gendry 会将 `_limit` 解释为 `LIMIT` 子句。因此这里先清 `Limit/OrderBy` 再转换，双保险。MySQL 与 SQLite 均支持该写法（项目 DAO 同时服务两种后端，`Count` 结果扫描不依赖 `db` tag 映射）。

### 2.2 Storage 层：`APIKeyStorager.CountAPIKeyList`

`model/api_key/api_key.go` 的 `APIKeyStorager` 接口新增：

```go
CountAPIKeyList(ctx context.Context, filter *APIKeyFilter) (int64, error)
```

`storage/rdb/api_key/api_key.go` 实现：

```go
func (rpps *APIKeyStorager) CountAPIKeyList(ctx context.Context,
	filter *api_key.APIKeyFilter) (int64, error) {
	dbCtx, err := rpps.dbCtxFactory(ctx)
	if err != nil {
		return 0, err
	}

	// 复制并清空分页参数，保证 COUNT 统计的是过滤后的全集而不是当前页。
	var countFilter api_key.APIKeyFilter
	if filter != nil {
		countFilter = *filter
	}
	countFilter.Page = nil
	countFilter.PageSize = nil

	return dao.TAPIKeyCount(dbCtx, newAPIKeyFilterToParam(&countFilter))
}
```

复用 `newAPIKeyFilterToParam` 直接保证以下映射与列表查询 100% 同源（解决 #303 曾出现的漏过滤条件问题）：
`ProductName`、`ID`、`InnerID`、`QuotaPlanID`、`RouteRulesID`、`Enable`（来自 `Enabled`）、`EntityID`、`UnlimitedQuota` 以及非空 `Key` 转换出的 `KeyHash`。

### 2.3 Manager 层：`APIKeyManager.CountAPIKeyList`

`model/api_key/api_key.go` 新增（不放进 `AtomExecute`，不做关联填充与 Redis 余额）：

```go
// CountAPIKeyList returns the number of API keys matching filter, ignoring pagination.
func (rppm *APIKeyManager) CountAPIKeyList(ctx context.Context, filter *APIKeyFilter) (int64, error) {
	return rppm.storager.CountAPIKeyList(ctx, filter)
}
```

### 2.4 `endpoints/openapi_v1/api_key/list.go` 接线

将 `:94-103` 的 `countFilter` + 二次 `FetchAPIKeyList` 整块替换为：

```go
total, err := container.APIKeyManager.CountAPIKeyList(req.Context(), filter)
if err != nil {
	return nil, err
}
```

`filter` 直接传入即可（storage/DAO 已双层保证忽略分页）。`pagination.Page`、`PageSize` 继续回填 `ResolvePagination` 后的生效值（默认 `1/20`）；`APIKeyListResponse.Pagination.Total` 字段类型保持 `int` 不变（避免任何 Go 结构体使用方类型变动），赋值 `resp.Pagination.Total = int(total)` 即可（JSON 输出均为数字）。

### 2.5 顺带优化：`entity/delete.go` 挂载检查

`endpoints/openapi_v1/entity/delete.go:63-71`：

```go
count, err := container.APIKeyManager.CountAPIKeyList(req.Context(), &api_key.APIKeyFilter{
	EntityID: deleteReq.EntityID,
})
if err != nil {
	return nil, err
}
if count > 0 {
	return nil, xerror.WrapConflictErrorWithMsg("cannot delete entity with associated api-keys")
}
```

该接口对挂载检查语义（存在任意一条即 409）完全不变，测试 fake `fakeDeleteAPIKeyStorager` 通过 `countAPIKeyListFn` 按 `EntityID` 过滤计数即可保持原有用例通过。

## 3. 关联对象批量预加载（`populateAssociatedDataBatch`）

### 3.1 为什么不直接改 `shared` 大接口，也不改 adapter 构造函数返回类型

- `shared.RouteRulesStorager` 在 8+ 个测试包中有手写 mock；`shared.QuotaPlanStorager` / `shared.RateLimitPolicyStorager` 也有 `model/entity`、`model/icluster_conf` 的跨包 fake。直接加接口方法会迫使大量无关 mock 同步改签名。
- `NewQuotaPlanStoragerAdapter` / `NewRateLimitPolicyStoragerAdapter` / `NewEntityStoragerAdapter` 当前返回 `shared.*Storager` 接口（`components.go:423-426` 以接口静态类型传给 `NewAPIKeyManager`）。若只给 `api_key` 本地接口加方法而不动构造函数返回类型，`components.go` 编译不过；而 `model/quota` 已经 import `model/api_key`（`balance_sync.go`、`quota_plan_manager.go`），不能反过来 import `api_key` 引用其接口。
- 采用「**具体实现提供批量方法 + `api_key` 内部窄接口类型断言 + 非批量实现回退单查**」后：`shared` 接口零变更、构造函数签名零变更、`components.go` 零变更、无关包测试 mock 零变更。生产 wiring 中的四个具体实现全部实现批量方法（可用 adapter/storager 包的测试保证），回退分支只被旧单测 mock 触发。

### 3.2 `model/api_key` 内的窄批量接口定义

在 `model/api_key/api_key.go` 新增（非导出）：

```go
type quotaPlanBatchFetcher interface {
	FetchQuotaPlansByIDs(ctx context.Context, ids []int64) (map[int64]*shared.QuotaPlanParam, error)
}

type rateLimitPolicyBatchFetcher interface {
	FetchRateLimitPoliciesByIDs(ctx context.Context, ids []int64) (map[int64]*shared.RateLimitPolicyParam, error)
}

type routeRulesBatchFetcher interface {
	FetchRouteRulesByIDs(ctx context.Context, ids []int64) (map[int64]*shared.RouteRulesParam, error)
}

type entityBatchFetcher interface {
	FetchEntitiesByIDs(ctx context.Context, ids []string) (map[string]*shared.EntitySummary, error)
}
```

> `shared.QuotaPlanParam` 和 `shared.RateLimitPolicyParam` 都没有 `ID` 字段（`shared/types.go:33-41,79-82`），所以批量方法必须返回以关联 ID 为 key 的 `map`，不能返回 slice 让上层猜 ID。内部存储/领域对象 `quota.QuotaPlanParam.ID`、`rate_limit_policy.RateLimitPolicyParam.ID`、`entity.EntityParam.EntityID`、`shared.RouteRulesParam.ID` 都有标识字段，足够 adapter 构建 map。

### 3.3 底层 Filter 与批量方法实现

#### A. QuotaPlan

1. `model/quota/quota_plan.go`：`QuotaPlanFilter` 增加 `IDs []int64`。
2. `storage/rdb/quota/quota_plan.go`：`quotaPlanFilterToParam` 增加 `IDs: filter.IDs`；`dao.TQuotaPlanParam` 增加 `IDs []int64 \`db:"id,in"\``。注意调用方只设 `IDs` 不设 `ID`（`TQuotaPlanParam` 无 `Limit` 字段，无需处理分页）。
3. `model/quota/quota_plan.go`：
   - 抽取 `toSharedQuotaPlanParam(result *QuotaPlanParam) *shared.QuotaPlanParam`，让现有 `quotaPlanStoragerAdapter.FetchQuotaPlan`（`:88-104`）与新增批量方法共用，字段逐一对应（不含 `ID` 字段，与单查完全一致）。
   - `quotaPlanStoragerAdapter` 新增方法：

```go
func (a *quotaPlanStoragerAdapter) FetchQuotaPlansByIDs(ctx context.Context, ids []int64) (map[int64]*shared.QuotaPlanParam, error) {
	rst := make(map[int64]*shared.QuotaPlanParam, len(ids))
	if len(ids) == 0 || a.storager == nil {
		return rst, nil
	}
	list, err := a.storager.FetchQuotaPlanList(ctx, &QuotaPlanFilter{IDs: ids})
	if err != nil {
		return nil, err
	}
	for _, item := range list {
		if item != nil && item.ID != nil {
			rst[*item.ID] = toSharedQuotaPlanParam(item)
		}
	}
	return rst, nil
}
```

#### B. RateLimitPolicy

1. `model/rate_limit_policy/rate_limit_policy.go`：`RateLimitPolicyFilter` 增加 `IDs []int64`。
2. `storage/rdb/rate_limit_policy/rate_limit_policy.go`：`rateLimitPolicyFilterToParam` 增加 `IDs: filter.IDs`；`dao.TRateLimitPolicyParam` 增加 `IDs []int64 \`db:"id,in"\``。
3. 把现有 `rateLimitPolicyStoragerAdapter.FetchRateLimitPolicy`（`:161-196`）里 `tpmConfigs`/`rpmConfigs`/`Rules` 的转换抽成 `toSharedRateLimitPolicyParam(result *RateLimitPolicyParam) *shared.RateLimitPolicyParam`（保留 `make([]shared.TPMConfig, 0, ...)` 使空规则序列化为 `[]` 而非 `null` 的既有行为），单查与批量 `FetchRateLimitPoliciesByIDs(ctx, ids []int64) (map[int64]*shared.RateLimitPolicyParam, error)` 共用。

#### C. RouteRules

1. `dao.TRouteRulesParam` 增加 `IDs []int64 \`db:"id,in"\``。
2. `storage/rdb/route_rules/route_rules.go` 新增方法（直接复用 `dao.TRouteRulesList` 和 `routeRulesDataToParam`，保证 `Rules` JSON 解析及 `ID` 填充与 `FetchRouteRulesByID` 完全一致）：

```go
func (s *RouteRulesStorager) FetchRouteRulesByIDs(ctx context.Context, ids []int64) (map[int64]*shared.RouteRulesParam, error) {
	rst := make(map[int64]*shared.RouteRulesParam, len(ids))
	if len(ids) == 0 {
		return rst, nil
	}
	dbCtx, err := s.dbCtxFactory(ctx)
	if err != nil {
		return nil, err
	}
	list, err := dao.TRouteRulesList(dbCtx, &dao.TRouteRulesParam{IDs: ids})
	if err != nil {
		return nil, err
	}
	for _, one := range list {
		if one != nil {
			rst[one.ID] = routeRulesDataToParam(one)
		}
	}
	return rst, nil
}
```

> 不能复用已有的 `FetchRouteRulesList`：它返回的是不含 `Rules` 详情的 `RouteTableParam`（`storage/rdb/route_rules/route_rules.go:186-198`），且内存分页前全查再截断，不适合本场景。也不要调 `FetchAllRouteRules`（会无差别拉全系统 Entity/Global 路由规则）。

#### D. Entity

1. `model/entity/entity.go`：`EntityFilter` 增加 `EntityIDs []string`（不动 `shared.EntityFilter`）。
2. `storage/rdb/entity/entity.go`：
   - `entityFilterToParam`（`:114-145`）**必须把 `len(filter.EntityIDs) > 0` 加进 `hasCondition`**，否则只有 `EntityIDs` 时会命中 `if !hasCondition && ... { return nil }` 而丢失过滤条件；
   - 返回的 `dao.TEntityParam` 增加 `EntityIDs: filter.EntityIDs`；`dao.TEntityParam` 增加 `EntityIDs []string \`db:"entity_id,in"\``。
   - 批量路径不传 `Page/PageSize`，因此 `param.Limit` 保持 nil。
3. `model/entity/entity_manager.go` 的 `entityStoragerAdapter`（`:778-802`）新增：

```go
func (a *entityStoragerAdapter) FetchEntitiesByIDs(ctx context.Context, ids []string) (map[string]*shared.EntitySummary, error) {
	rst := make(map[string]*shared.EntitySummary, len(ids))
	if len(ids) == 0 || a.entityStorager == nil {
		return rst, nil
	}
	list, err := a.entityStorager.FetchEntityList(ctx, &EntityFilter{EntityIDs: ids})
	if err != nil {
		return nil, err
	}
	for _, e := range list {
		if e != nil && e.EntityID != nil {
			rst[*e.EntityID] = &shared.EntitySummary{ID: e.EntityID, Name: e.Name, Type: e.Type}
		}
	}
	return rst, nil
}
```

抽取单查 `FetchEntity`（`:784-802`）中的 summary 构造小函数共用更佳，字段同为 `id/name/type`。

### 3.4 `populateAssociatedDataBatch` 主流程与关键细节

在 `model/api_key/api_key.go` 中把 `FetchAPIKeyList` 事务内的循环（`:214-218`）替换为单次调用：

```go
err = rppm.txn.AtomExecute(ctx, func(ctx context.Context) error {
	list, err = rppm.storager.FetchAPIKeyList(ctx, filter)
	if err != nil {
		return err
	}
	return rppm.populateAssociatedDataBatch(ctx, list)
})
```

`populateAssociatedDataBatch` 结构（逻辑骨架）：

1. **空列表短路**：`if len(list) == 0 { return nil }`，不发任何关联查询。
2. **默认值初始化**（与 `populateAssociatedData` 的 `:262-277` 逐行一致）：
   - `one.QuotaPlan == nil` → `&shared.QuotaPlanParam{}`
   - `one.RateLimitPolicy == nil` → `&shared.RateLimitPolicyParam{}`
   - `one.RouteRules == nil` → `&shared.RouteRulesParam{Enabled: &enabledFalse, Rules: []*shared.AiRouteRuleParam{}}`（注意若 `one.RouteRules` 非 nil 但字段为 nil，原函数也会补 `Enabled=false`、`Rules=[]`，同样保留这段初始化）。
3. **收集去重非空 ID**：遍历 `list` 收集 `QuotaPlanID`、`RateLimitPolicyID`、`RouteRulesID`（非 nil int64）、`EntityID`（非 nil 且 `*EntityID != ""`——单查路径 `EntityID != nil` 即查询，空字符串不会命中 `uk_entity_id` 记录，跳过空串结果等价且省一次无效查询）。按固定常量 `batchInChunkSize = 500` 分块（`P≤100` 时每类只有 1 块；无分页内部调用时防御性分块）。
4. **按依赖类型分别批量拉取并回填**（任一批量查询返回 `err != nil` 立即返回错误，与单查 fail-fast 一致）：

```go
if len(quotaPlanIDs) > 0 && rppm.quotaPlanStorager != nil {
	if bf, ok := rppm.quotaPlanStorager.(quotaPlanBatchFetcher); ok {
		plans, err := fetchQuotaPlansChunked(ctx, bf, quotaPlanIDs) // 内部按 500 分块合并 map
		if err != nil {
			return err
		}
		for _, one := range list {
			if one.QuotaPlanID == nil {
				continue
			}
			if p, hit := plans[*one.QuotaPlanID]; hit && p != nil {
				// 关键：按值拷贝，避免多个 key 共享同一 *QuotaPlanParam 指针，
				// 后续 populateQuotaBalances 原地写 Balance 时互相覆盖。
				planCopy := *p
				planCopy.Balance = nil // 由后续 populateQuotaBalances 统一填充，避免残留
				one.QuotaPlan = &planCopy
			}
		}
	} else {
		// 回退：仅供未实现批量方法的旧单测 mock 使用，逻辑同原单查循环
		for _, one := range list {
			if one.QuotaPlanID != nil {
				p, err := rppm.quotaPlanStorager.FetchQuotaPlan(ctx, *one.QuotaPlanID)
				if err != nil { return err }
				if p != nil { one.QuotaPlan = p }
			}
		}
	}
}
```

其余三类同理（`RateLimitPolicy`、`RouteRules` 无共享指针原地写问题，但批量方法返回的都是每次新建的结构体；`Entity` 命中 map 时赋 `entityMap[*one.EntityID]`，未命中保持 nil——与原 `one.Entity = entity` 语义一致：原代码在 `EntityID != nil` 且 `entity == nil` 时也会把 `one.Entity` 设为 nil）。

> 注意原 `populateAssociatedData` 的一个细微点：若 `one.QuotaPlanID != nil` 但单查返回 `nil`（关联行被删），原代码保持第 2 步的空 `&shared.QuotaPlanParam{}` 而不赋 nil；批量回填同样只在 `hit && p != nil` 时覆盖，保证行为一致。`Entity` 不同：原代码无条件 `one.Entity = entity`（nil 会赋成 nil），`Entity` 字段 tag 为 `omitempty`，两者 JSON 都不出现 `entity`，一致。
>
> 为减少 4 段回退代码重复，也可以把「单 key 默认值初始化」保留成 `initAssociatedDefaults(one)` 供单查 `populateAssociatedData` 与批量方法共用；批量未命中某类时该类的单查回退单独抽 4 个小函数（各 ~15 行），可读性更好。

### 3.5 `gendry` `IN` 条件注意事项

项目 DAO 已大量使用 `db:"字段,in"`（如 `table_clusters.go:98` 的 `IDs []int64 \`db:"id,in"\``、`table_providers.go:184` 的 `Names []string \`db:"name,in"\``），`struct2map`（`internal/builder.go:88-92`）会生成键 `"id in"` 交给 gendry 编译为 `id IN (?, ?, ...)`（SQLite/MySQL 均兼容）。

必须遵守两条约束：
- **批量 Param 只设 `IDs`，`ID` 必须保持 nil**（否则 `"id"` 与 `"id in"` 同时出现在 `where` map，产生 `id = ? AND id IN (...)` 的矛盾条件）。本方案批量方法全部构造新的 `T*Param{IDs: ids}` 或在独立 filter 路径只映射 `IDs`，天然满足。
- **调用 DAO 前保证 `len(IDs) > 0`**：批量 storager/adapter 已在 `len(ids) == 0` 时短路，避免空 slice 触发 `"id in": []`（Go 中非 nil 空切片的 `reflect.Value.IsZero()` 为 false，`struct2map` 不会跳过它）。

## 4. 去掉 `newResponse` 中的重复 Redis 读取

`endpoints/openapi_v1/api_key/list.go:119-140` 改为：

```go
func newResponse(ctx context.Context, list []*api_key.APIKeyParam) ([]*api_key.APIKeyParam, error) {
	v, err := iauth.MustGetVisitor(ctx)
	if err != nil {
		return nil, err
	}
	readonly := v.IsSystemReadonly()

	if readonly {
		for _, one := range list {
			if one.Key != nil {
				*one.Key = xmask.Secret(*one.Key)
			}
		}
	}
	return list, nil
}
```

说明：
- `ctx` 参数仍被 `iauth.MustGetVisitor` 使用，`OneAction`（`one.go:62`）继续原样调用，无需改 `one.go`。
- 原代码 `list[i].RemainingQuota = remainingQuota` 被删除后，`APIKeyParam.RemainingQuota` 保持 nil，`json:"remaining_quota,omitempty"` 使其不出现在响应 JSON 中（兼容性分析见 `api-changes.md`）。
- 详情接口 `FetchAPIKey` 内部已调用 `populateQuotaBalance`（`api_key.go:252-256,360-378`）填充 `one.QuotaPlan.Balance`，列表接口已调用 `populateQuotaBalances`，两者的 `balance.used`/`balance.remaining` 计算（含负余额时 used 如实、remaining 钳 0、无限配额 sentinel=100000000）与 issue #1476 口径一致。
- `GetRemainingQuota` 函数本身（`api_key.go:176-204`）**保留不删**（避免破坏外部潜在引用，其既有单测 `TestGetRemainingQuota` 不受影响），仅列表/详情的 HTTP endpoint 不再调用它。

## 5. 索引与 SQL 形态核对

无需新增索引或修改 `db_ddl.sql` / `db_ddl_sqlite.sql`：

| 查询 | WHERE 条件与索引依据 |
|---|---|
| 分页列表 `SELECT * FROM api_keys` | `product_name` 有 `idx_product_name`，`entity_id` 有 `idx_entity_id`（`db_ddl.sql:319-320`），`enable`/`unlimited_quota` 作为索引后过滤；`LIMIT offset, size` 下推不变（见 §7 深分页备注） |
| `SELECT count(*) FROM api_keys` | 与列表完全相同的 WHERE；MySQL InnoDB 走可用二级索引或聚簇索引扫描，数据量为单表行数级但远低于原「全行 SELECT + 解密 + 4N 关联查询」，且无需把行内容传回应用 |
| `quota_plans` `WHERE id IN (...)` | 主键 `id`（`db_ddl.sql:423`） |
| `rate_limit_policies` `WHERE id IN (...)` | 主键 `id`（`db_ddl.sql:493`） |
| `route_rules` `WHERE id IN (...)` | 主键 `id`（`db_ddl.sql:602`） |
| `entities` `WHERE entity_id IN (...)` | 唯一索引 `uk_entity_id(entity_id)`（`db_ddl.sql:404`） |

## 6. 测试方案

### 6.1 单元测试

#### A. `model/api_key`（`api_key_test.go` / `mocks_test.go`）

给 `APIKeyStorager` fake 补 `countAPIKeyListFn` / `CountAPIKeyList`。对关联 storager fake 的批量支持建议用**专用包装 fake**（或在 fake 批量方法内：若 `fetch*ByIDsFn == nil` 则循环调既有单查回调），保证旧的 `fetchQuotaPlanFn` 等用例行为不变。

新增用例：

1. `TestAPIKeyManager_FetchAPIKeyList_BatchPopulatesWithoutPerItemQueries`：
   - 构造 50 条 key，覆盖全有/部分有/全无 4 类外键 ID、相同外键 ID 重复引用、外键 ID 对应记录不存在（map 未命中）；
   - 4 个 fake 同时实现批量方法并记录批量调用次数、单查方法计数置零；
   - 断言：4 类批量方法各调用 **1** 次（去重后的 ID 集合大小正确），4 类单查方法均调用 **0** 次；默认空对象、`RouteRules.Enabled=false`、未命中时保留占位对象等行为与单查一致；结果 JSON（`json.Marshal`）与旧版逐条 `populateAssociatedData` 构造的期望结果深度相等。
2. `TestAPIKeyManager_FetchAPIKeyList_SharedQuotaPlanBalanceNotAliased`：
   - 两个 key（不同 `Key` 字符串）共享同一个 `QuotaPlanID`，plan `Quota=100`、非 unlimited；
   - fake `BatchGetRemaining` 对两个 key 返回不同剩余量（如 80 和 30）；
   - 断言返回的两个 `one.QuotaPlan` 指针不同，`Balance.Remaining` 分别为 80 和 30，`Used` 分别为 20 和 70，互不覆盖。
3. `TestAPIKeyManager_FetchAPIKeyList_BatchErrorAndRedisDegrade`：
   - 任一批量 `IN` 查询返回 error → `FetchAPIKeyList` 返回该 error；
   - `BatchGetRemaining` 返回 error → `FetchAPIKeyList` 不返回 error（仅 Warn 降级），列表主数据与关联字段仍返回。
4. `TestAPIKeyManager_FetchAPIKeyList_EmptyAndNilIDs`：空 `list`、所有外键全 nil 时不调用任何关联批量方法且不报错。
5. `TestAPIKeyManager_CountAPIKeyList`：透传 filter 给 storager 并返回 count/error，不调用关联 storager 和 `quotaCache`（用计数 fake 断言 0 调用）。
6. 回退分支：显式传入不支持批量接口的单查 fake，确认 `FetchAPIKeyList` 仍能通过原单查路径填全关联（覆盖旧 mock 兼容路径）。

#### B. Adapter / Storage / DAO 单测

- `model/quota/quota_plan` / `adapters_test.go`、`model/rate_limit_policy`（如 `rate_limit_policy_batch_test.go`）、`model/entity`：
  - `Fetch*ByIDs` 对 fake 底层 `Fetch*List` 收到的 filter `IDs` 断言正确，返回 map key 为对应 ID，转换结果与单查 `Fetch*` 完全一致（含 `RateLimitPolicy.Rules.TpmConfigs` 空切片非 nil）。
- `storage/rdb/entity`：
  - 传 `EntityFilter{EntityIDs: []string{"e1", "e2"}}` 时生成的 SQL 含 `entity_id IN` 且参数为两个值（**防 `hasCondition` 漏加的回归测试**），且不带 `LIMIT`。
- `storage/rdb/api_key/api_key_test.go` 与 `storage/rdb/internal/dao`：
  - `CountAPIKeyList` 在传入带 `Page=2, PageSize=5` 和 `Enabled`/`EntityID`/`UnlimitedQuota` 组合过滤时，返回匹配总数而非 5；无匹配返回 0。
- `endpoints/openapi_v1/api_key/list_test.go`（新增或补充到现有文件）：
  - 系统只读角色 visitor 调 `ListAction`/`OneAction` 路径下 `key` 被 `xmask.Secret` 掩码；普通管理员为明文；
  - 给 `container.QuotaCacheSingleton` 替换为计数 fake（或构造 manager 使用 batch-only cache），断言 HTTP 列表过程 `GetRemaining`（单 key 接口）调用次数为 **0**。

#### C. 必须同步补 `CountAPIKeyList` 方法的既有 fake（实施核实共 8 处）

5 处带 `var _ api_key.APIKeyStorager` 编译断言，另有 3 处未写 `var _`、直接传给构造函数（Phase 5 跑全量 `endpoints/...` 时编译器捕获）：

1. `model/api_key/mocks_test.go`（`fakeAPIKeyStorager`）
2. `model/quota/mocks_test.go`（`fakeAPIKeyStorager`）
3. `model/rate_limit_policy/mocks_test.go`（`fakeAPIKeyStorager`）
4. `model/imods/mocks_test.go`（`fakeAPIKeyStorager`）
5. `endpoints/openapi_v1/entity/delete_test.go`（`fakeDeleteAPIKeyStorager`）
6. `endpoints/innerapi_v1/ai_route/export_test.go`（`fakeAPIKeyStoragerForAIRoute`）
7. `endpoints/innerapi_v1/mod_api_key/export_test.go`（`fakeAPIKeyStoragerForRule`）
8. `endpoints/innerapi_v1/rate_limit_policy/export_test.go`（`fakeAPIKeyStoragerForRateLimit`）

加上 `model/api_key` 里 `entity/delete` 行为验证：`delete_test.go` 中 `CountAPIKeyList` 的 fake 实现需按 `filter.EntityID` 过滤底层 key 切片长度（而不是恒返回固定值），保证「有挂载 AK 返回 409、无挂载返回可删除」的原断言继续有效。

### 6.2 集成测试（`test/integration/tests/api_key/list/list_test.go`）

保留既有 `AK-2-001` ~ `AK-2-007`（默认分页、相邻页、非法值 422、过滤 `total` 一致）全部通过，并补充：

已按 Phase 6 设计文档 `test/integration/tests/api_key/design.md` §7.4.8~7.4.11 落地（以下编号与实现一致）：

| 用例 | 步骤与断言 |
|---|---|
| `AK-2-008 组合过滤与多页 total 一致性` | `entity_id` 隔离的 25 个 key（`enabled` 13 true/12 false、`unlimited_quota` 5 true）；无额外过滤 `page_size=10` 三页 `total=25`（10/10/5 条）且 ID `ElementsMatch` 精确等于全集；`enabled=true` → `total=13`；`enabled=true&unlimited_quota=true` → `total=3`；`enabled=false` 两页 `total=12` 且 ID 合并精确匹配 |
| `AK-2-009 批量预加载嵌套字段与详情一致且不含 remaining_quota` | Key A（RMB `1234.5678`、TPM/RPM/`max_concurrency`/`batch_limits`、非空 `route_rules`、Entity 挂载）、Key B（不同 plan 与规则名 `"r-b"`）、Key C（默认最小创建）：列表与详情的 `quota_plan`/`rate_limit_policy`/`route_rules`/`entity` `assert.Equal` 深度相等；列表与详情 `remaining_quota` 键均不存在 |
| `AK-2-010 批量实时余额读取与欠费口径` | `sm.SetQuotaRemaining` 分别写 `600` 和 `-50`：列表 `balance` 分别为 `used=400/remaining=600` 与欠费 `used=1050/remaining=0`，且与详情 `balance` 相等 |
| `AK-2-011 超 20 条时无分页参数仍默认 20 条且跨页不重复` | 25 个 fixture key 下无 `page/page_size` → `page=1,page_size=20,total=25,len=20`；只传 `page=2` → `page=2,page_size=20,total=25,len=5`，两页 ID 合并精确等于 25 个 ID |
| 只读角色掩码回归（既有用例） | 复用 `tests/auth/readonly_admin` 的 `AUTH-16-010`（列表掩码）与 `AUTH-16-011`（详情掩码），Phase 9 已跑通 |
| `AK-2-012` 列表 SQL 查询条数常数级性能锁 | 独立 `StartServerWithMonitorAuto` 实例 + 25 个带齐 4 类关联的非无限配额 key；用监控端口 Prometheus `sql_access` 计数差值断言 5 次请求的列表 SELECT / COUNT(*) / 4 类关联 `IN` SELECT 增量均精确 = 5，且 `page_size=1` 与 `20` 增量完全一致（不写墙钟耗时阈值） |
| `AK-2-013` 列表 Redis 命令数与页大小无关 | 同实例下用 `miniredis.CommandCount()` 测量 5 次请求增量：`page_size=20` 与 `page_size=1` 均精确 = 5（每次请求仅 1 条 MGET，无单 key GET） |

> 不在 CI 集成测试中写死「耗时 < X ms」或依赖数据库慢查询日志的脆弱断言。O(1) 查询次数的硬保证放在 §6.1 的 fake 调用次数断言；真实 DB/Redis 的 SQL 条数与耗时改善在本地按 §8 验证步骤实测记录。

## 7. 深分页与后续可选优化（不在本 issue 内实施）

- `page_size ≤ 100` 下 `LIMIT (page-1)*page_size, page_size` 在页码极深（如 `page=100000`）时仍有 MySQL offset 扫描成本，但这属于深分页通用课题，且 `api_keys` 账号内规模通常在数千以内；本 issue 解决的是「每页请求固定做全量 N 行的关联与解密」。不在本次引入游标分页，避免改变 API 契约。
- 若后续出现多 key 共享关联表数据的跨请求缓存诉求，也应在 model 层引入带 TTL/失效的版本化缓存，而非退回单条查询；本次不需要。

## 8. 验证步骤

```bash
cd ai-gateway-api

# 1) 编译与静态检查
go build ./...
go vet ./model/api_key/ ./model/quota/ ./model/rate_limit_policy/ ./model/entity/ \
  ./storage/rdb/api_key/ ./storage/rdb/entity/ ./storage/rdb/route_rules/ \
  ./endpoints/openapi_v1/api_key/ ./endpoints/openapi_v1/entity/

# 2) 单元测试（含 model 覆盖率门禁，AGENTS.md 要求 ≥70%）
go test ./model/api_key/ ./model/quota/ ./model/rate_limit_policy/ ./model/entity/ \
  ./storage/rdb/api_key/ ./storage/rdb/entity/ ./storage/rdb/route_rules/ \
  ./endpoints/openapi_v1/api_key/ ./endpoints/openapi_v1/entity/ -count=1 -v
make test-model
make test-model-cover-gate
go test ./... -count=1

# 3) 集成测试（SQLite 快速定向 + MySQL 回归）
cd test/integration
AIAPI_FORCE_SQLITE=1 go test -count=1 -p 1 -run 'TestAPIKey_List|TestEntity_Delete' \
  ./tests/api_key/list/ ./tests/entity/... -v
```

本地性能与 SQL 条数实测（可选但建议将结果补录到本节下方实施记录）：
1. 在本地库创建 1 个账号下 1,000 个 API Key（每个均关联 quota_plan / rate_limit_policy / route_rules / entity）。
2. 开启 `RunTime.RecordSQL = true` 或临时在 `storage/rdb` 层挂 SQL 计数器（也可直接统计 `SQLRecord` 日志行数）。
3. 请求 `GET /open-api/v1/api-keys?page=1&page_size=20` 与 `page=5&page_size=20`，统计单次请求的 SQL 总条数（预期 ≤6）、`SELECT` 带 `IN` 的条数（4 类各 1）、是否出现 `count(*)` 以及**不再出现无 `LIMIT` 的 `api_keys` 全量查询**。
4. 对比修复前后接口 P95 耗时与 DB 慢查询条数，将实测数据回填到 `change-summary.md` §5 表格下方作为实施记录。

## 9. 备选方案评估

| 方案 | 做法 | 结论 |
|---|---|---|
| A（采纳） | 4 类关联批量 `IN` 预加载 + `SELECT count(*)` + 去掉 `GetRemainingQuota` | 完整保留响应结构，SQL 降为常数条、Redis 去 N+1；对调用方与前端零破坏 |
| B | 列表不展开 `route_rules` / `rate_limit_policy` 等重字段，仅详情展开 | `route_rules.rules` JSON 较长，看似能省网络；但列表仍需批量 quota_plan/rate_limit/entity 才能渲染当前表格，收益有限且改变详情抽屉加载完成前的兜底展示与契约字段；若未来要瘦身需单独 API 版本/字段参数设计，本 issue 不采纳 |
| C | 改 `FetchAPIKeyList` 返回 `(list, total, error)`（对齐 provider） | 签名耦合分页与列表，非分页调用方（`entity/delete` 等）被迫接受 `total`，且改动 `APIKeyManager` 与 storage 方法签名波及面更大；独立的 `CountAPIKeyList` 更清晰、可独立复用（entity 删除检查） |
| D | 不改 adapter，只把单查并发 goroutine 并行发出 | 仍是 O(N) SQL 和连接数争抢，甚至加剧 MySQL 连接池耗尽；否决 |
| E | 给 `shared.*Storager` 接口统一加批量方法 | 类型层面最显式，但需改动 10+ 个无关包的 mock 和构造函数返回类型（且 `model/quota` 不能反向 import `api_key`），变更噪音大；采用本地窄接口断言获得同等生产效果且影响面最小 |

## 10. 文档同步计划（实施 Step 3 / Step 4 / Step 6 时执行）

本次只新增 `modifications/` 方案文档，不改代码；后续实施代码时同步更新以下长期文档：

| 文件 | 同步内容 |
|---|---|
| `design-docs/api-define/OpenAPI接口定义/api-keys.md` §2.2 | 接口契约不变；可在 `list` 字段说明补一句「关联对象由服务端批量加载；余额统一见 `quota_plan.balance`」（若 `remaining_quota` 按本方案省略，文档原本就无此字段，无需删） |
| `design-docs/sys-design/模型层设计文档.md` | §3.4/§3.5 `APIKeyManager` 装配与适配器说明补充批量 `Fetch*ByIDs` 方法与 `CountAPIKeyList`；约 `:1128` 的 `APIKeyParam` 示例中 `RemainingQuota` 类型顺手修正为 `*float64`（现文档误写为 `*int64`，代码为 `*float64`）或注明仅保留字段不再由列表 endpoint 赋值 |
| `design-docs/sys-design/存储层设计文档.md` | §3.3.2 `APIKeyStorager` 方法清单（`:348`）加入 `CountAPIKeyList`；§2.3.2 `TAPIKeyParam` / 批量 `,in` 查询约定处补 `TAPIKeyCount` 剥离 `Limit/OrderBy` 的说明 |
| `design-docs/sys-design/接口层设计文档.md` | API-Key 列表条目（`:283`）与分页约定小节（§4.4.6 附近）补充：`total` 使用 DAO `COUNT(*)` 而非全量拉列表；列表关联数据走批量预加载，余额由 model 批量读 Redis，endpoint 层禁止再逐 key 调缓存 |
| `design-docs/sys-design/details/`（Step 6 判断） | 不新增 details 文档：批量预加载与 `COUNT(*)` 属于通用查询范式，写进模型/存储/接口层设计文档即可，不单独沉淀机制文档；无需改 `summary.md` 索引 |


---

## 11. 实施与验证记录（2026-12-28）

本次已按 `ai-gateway-api-rd-workflow` skill 完成 Phase 0~10，并执行了 Phase 6 配套的 `ai-gateway-api-integration-test-design` 清单自检。

### 11.1 与初稿方案的差异（实现期确认项）

1. **`APIKeyStorager` 测试 fake 共改 8 处而非 5 处**：除 5 处带 `var _ api_key.APIKeyStorager` 编译断言的 fake 外，`endpoints/innerapi_v1/{ai_route,mod_api_key,rate_limit_policy}/export_test.go` 还有 3 处直接传给构造器的 fake，已在 Phase 5 补齐。
2. **`EntityFilter.EntityIDs` 加 `form:"-"`**：`lib/xreq/internal/binding.go:121` 对 `tag == "-"` 跳过绑定；不加标签时 `EntityIDs` 会默认按字段名从 query 绑定，加 `form:"-"` 杜绝外部参数触发内部批量过滤。
3. **默认值初始化收敛为 `initAssociatedDefaults`**：单查 `populateAssociatedData` 与批量 `populateAssociatedDataBatch` 共用同一默认值初始化函数，避免两处默认值漂移；批量回填拆成 `batchPopulateQuotaPlans` 等 4 个小方法。
4. **新增单测文件与测试函数**：
   - `model/api_key/api_key_list_batch_test.go`：`TestFetchAPIKeyList_BatchPopulateConstantQueries`、`..._BatchSharedQuotaPlanBalanceIsolation`、`..._BatchChunkingAndEmpty`、`..._BatchErrorRedisDegradeAndFallback`、`TestCountAPIKeyList_Manager`。
   - `model/api_key/api_key_list_wiring_test.go`：`TestAPIKeyListProductionAdaptersUseBatch`（运行时类型断言 + 真实 adapter 零单查验证）。
   - `model/quota/adapters_batch_test.go`、`model/entity/entity_adapter_batch_test.go`、endpoint `endpoints/openapi_v1/api_key/list_test.go`（`TestListAction_CountAndNoPerKeyRedis`）。
   - SQLite 实库测试：`storage/rdb/api_key`（`TestCountAPIKeyList_IgnoresPageAndMatchesFilters`）、`storage/rdb/entity`（`TestFetchEntityList_ByEntityIDs`）、`storage/rdb/route_rules/route_rules_test.go`（新增包测试文件，`TestFetchRouteRulesByIDs`）及 filter `IDs` 转换测试。
5. **集成测试用例编号与 `design.md` 同步**：`AK-2-008`~`AK-2-011` 按 §6.2 落地；同时补齐了 `design.md` 中漏登的 `AK-2-004`~`AK-2-007` 设计与统计表数字；`remaining_quota` 处理与 Phase 2 的 `api-keys.md` §2.2/§2.3 契约更新一致。

### 11.2 验证结果汇总

- **环境说明**：Windows Git Bash 未安装 `make`，`make test-model` 与 `make test-model-cover-gate` 用等价 `go test` 命令执行；未配置本地 MySQL DSN，集成测试均使用 `AIAPI_FORCE_SQLITE=1` 后端（`-p 1` 串行包执行避免 Windows 日志文件占用），服务进程为最新 `go build -o ai-gateway-api.exe .` 二进制。
- **单元测试**：`go test ./model/... ./lib/...`、 `./endpoints/...`、 `./storage/rdb/...` 全部通过；全量 `go test -count=1 -timeout 300s ./...` → **110 包 `ok`、0 FAIL**。model 总覆盖率 **85.6%**（阈值 70%，临时 `model_coverage.out` 已删除）。
- **集成测试**：`tests/api_key/list`（001~007 + 008~011）、`tests/api_key/...` 全量、`tests/innerapi/mod_api_key`、`tests/entity/...`（10 包）、`tests/innerapi/rate_limit_policy`、`tests/auth/readonly_admin` 全部 `ok`。
- **Schema 测试**：`./tests/schema/...` 全部 PASS（`schema/report` 因未设置 `REPORT_MYSQL_DSN` 按既有约定跳过）。
- **MySQL 与性能计数补充验证（2026-12-28 追加，使用本机 127.0.0.1:3307 MySQL 8.4.9 实例 `root@tcp(127.0.0.1:3307)/`）**：
  - 新增 `test/integration/tests/api_key/list/perf_count_test.go`（`TestAPIKeyListPerformanceCounts`，用例 `AK-2-012`/`AK-2-013`，已在 `design.md` 登记详细设计）；同时给 `TAPIKeyCount` 补齐了与 `internal.QueryList` 一致的 `SQLRecord` 计时与 `sql_access` 指标上报（单测验证单次调用 `sql_access` 增量为 1），既让 COUNT(*) 纳入生产 SQL 监控，也使集成测试能覆盖到它。
  - 性能用例在 SQLite 与 MySQL 8.4.9 上各连续跑 3 次（`-count=3`）全部 PASS，无抖动；实测每次列表请求固定 **1 条分页 SELECT + 1 条 COUNT(*) + 4 条关联 IN SELECT（共 6 条 SQL）与 1 次 MGET**（Redis 命令增量每次请求精确 1，P=1 与 P=20 一致）。
  - MySQL 常规集成回归：`tests/api_key/...`（10 包）+ `tests/innerapi/mod_api_key` + `tests/entity/...`（10 包）+ `tests/innerapi/rate_limit_policy` + `tests/auth/readonly_admin` 共 **23 包全部 `ok`**。
  - MySQL `-tags mysql` 并发用例 `TestAPIKey_CreateConcurrentMySQL` PASS（700 个并发创建约 2.94s）；MySQL 下 `./tests/schema/...` 全部 PASS。
  - 临时测试库 `ai_gateway_it_*` 全部由框架 Shutdown 自动 DROP（已查询确认 0 残留）；用户原有的 3307 MySQL 进程未做任何停止或改动。
- **Git 与产物**：未执行 `git commit`/`git push`；临时测试二进制 `ai-gateway-api.exe` 与覆盖率临时文件均已清理。

### 11.3 Step 6 沉淀判断

不新增 `design-docs/sys-design/details/` 文档：本次为列表查询的批量预加载与 `COUNT(*)` 计数通用范式，设计约束已同步进《模型层设计文档》《存储层设计文档》《接口层设计文档》及 `api-keys.md`，长期约定集中在这三份文档维护即可。
