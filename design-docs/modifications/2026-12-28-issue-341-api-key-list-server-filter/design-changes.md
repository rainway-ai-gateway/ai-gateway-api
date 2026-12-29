# 设计变更：#341 API Key 列表服务端筛选/搜索/排序实现设计

## 1. 总体数据流

### 1.1 变更前（当前 HEAD `ed59cc6` + 前端 `6e5585b`）

```text
ApiKeyList.vue (server-pagination=true, client-filter=true)
 ├─ fetchData: GET /api-keys?page=1&page_size=20        [只传分页参数]
 └─ pageTable: 列搜索 → applyLocalFilter() 本地过滤这 20 条（不发请求）
              列排序 → sortChange() 本地排序这 20 条（不发请求、不派发 on-sort-change）

后端 ListAction:
 ├─ BindForm(APIKeyListReq{Page, PageSize, Enabled, EntityID, UnlimitedQuota})
 ├─ FetchAPIKeyList(filter)        分页 SELECT + ≤4 条关联 IN + 按 unit 分组 MGET
 ├─ newResponse(ctx, list)         只读角色 xmask.Secret 掩码
 └─ CountAPIKeyList(filter)        SELECT count(*)（复用 newAPIKeyFilterToParam）
```

### 1.2 变更后

```text
ApiKeyList.vue (server-pagination=true, 无 client-filter)
 ├─ 列搜索/筛选 → pageTable 派发 on-search-change(filters)
 │    └─ onSearchChange: searchParams = filters; page = 1; fetchData()
 ├─ 列排序       → pageTable 派发 on-sort-change({key, order})
 │    └─ onSortChange: 映射 sort_by/sort_order（normal 则清空）; page = 1; fetchData()
 └─ fetchData: GET /api-keys?page=...&page_size=...&<筛选>&sort_by=...&sort_order=...

后端 ListAction:
 ├─ BindForm(APIKeyListReq) + ValidatePagination + 长度/排序白名单校验（非法 422）
 ├─ 组装 APIKeyFilter（含 IDLike/DescriptionLike/.../SortBy/SortOrder）
 ├─ FetchAPIKeyList(filter)        [事务内]
 │    └─ storager.FetchAPIKeyList:
 │         ├─ buildAPIKeyListWhere  关联筛选预查窄 ID（共用当前 tx 的 dbCtx）→ 统一 WHERE map
 │         │                        matchNone=true 时直接短路返回空列表
 │         ├─ 写入 _limit 与白名单 _orderby → TAPIKeyListByMap（1 条分页 SELECT）
 │         └─ 事务内 populateAssociatedDataBatch（不变）→ 事务外 populateQuotaBalances（不变）
 ├─ newResponse(ctx, list)         只读角色 xmask.Secret 掩码（不变）
 └─ CountAPIKeyList(filter)        storager 调同一个 buildAPIKeyListWhere（剥离 _limit/_orderby）
                                  matchNone=true 返回 0；否则 TAPIKeyCountByMap 1 条 SELECT count(*)
```

模型层 `APIKeyManager.FetchAPIKeyList` 与 `CountAPIKeyList` 的函数体、事务边界、批量预加载、Redis 降级逻辑**全部不变**（它们已经把 `filter` 原样传给 `storager`）。新增筛选条件的解析全部收敛在 `storage/rdb/api_key` 的同一个 `buildAPIKeyListWhere` 函数中，保证 `list` 与 `total` 的过滤条件严格同源。

## 2. Endpoint 与 Model 层改动

### 2.1 `endpoints/openapi_v1/api_key/list.go`

`APIKeyListReq` 增加字段（`form` tag 与 HTTP 参数名一致）：

```go
type APIKeyListReq struct {
	Page           *int    `form:"page"`
	PageSize       *int    `form:"page_size"`
	Enabled        *bool   `form:"enabled"`
	EntityID       *string `form:"entity_id"`
	UnlimitedQuota *bool   `form:"unlimited_quota"`

	ID                     *string `form:"id"`
	Key                    *string `form:"key"`
	KeySuffix              *string `form:"key_suffix"`
	Description            *string `form:"description"`
	QuotaPlanUnlimited     *bool   `form:"quota_plan_unlimited"`
	RateLimitPolicyEnabled *bool   `form:"rate_limit_policy_enabled"`
	EntityName             *string `form:"entity_name"`
	SortBy                 *string `form:"sort_by"`
	SortOrder              *string `form:"sort_order"`
}
```

白名单与校验（放在 `list.go` 包级，供 `ListAction` 与单测复用）：

```go
var apiKeySortByWhitelist = map[string]struct{}{
	"id":          {},
	"description": {},
	"enabled":     {},
	"create_time": {},
}

func validateOptionalLength(name string, v *string, max int) error {
	if v != nil && len(*v) > max {
		return xerror.WrapParamErrorWithMsg("%s must be <= %d characters, got %d", name, max, len(*v))
	}
	return nil
}
```

`ListAction` 在既有 `ValidatePagination` 与 `entity_id` 校验之后追加：

1. 长度与 Key 检索互斥校验（失败均返回 `xerror.WrapParamErrorWithMsg`，HTTP 422）：
   - 长度：`id` ≤255、`key` ≤255、`description` ≤512、`entity_name` ≤512（均用 `len()` 字节）；
   - `key_suffix`：非 nil 且 `*KeySuffix != ""` 时，要求 `len(*KeySuffix) == 4` 且 `strings.IndexFunc(*KeySuffix, unicode.IsSpace) < 0`，否则 422 `key_suffix must be 4 non-whitespace characters, got ...`；空串视为未设置；
   - 互斥：`key`（非空）与 `key_suffix`（非空）同时存在时返回 422 `key and key_suffix are mutually exclusive`。
2. 排序校验：
   - `sortBy := ""`、`sortOrder := ""`；若 `listReq.SortBy != nil` 则取 `strings.TrimSpace(*listReq.SortBy)`（空串视为未传）。
   - `sortBy != ""` 时：必须命中 `apiKeySortByWhitelist`（用 `_, ok := apiKeySortByWhitelist[sortBy]` 判断），否则 422 `sort_by must be one of [id description enabled create_time], got %s`；`sortOrder` 取 `strings.ToLower(strings.TrimSpace(deref(listReq.SortOrder)))`，空则默认 `"asc"`，非 `asc`/`desc` 则 422。
   - `sortBy == ""` 且 `sortOrder`（`TrimSpace` 后）非空：422 `sort_order requires sort_by`。
3. 组装 `filter`：

```go
filter := &api_key.APIKeyFilter{
	ProductName:            &productName,
	Enabled:                listReq.Enabled,
	EntityID:               listReq.EntityID,
	UnlimitedQuota:         listReq.UnlimitedQuota,
	IDLike:                 listReq.ID,
	Key:                    listReq.Key,
	KeySuffix:              listReq.KeySuffix,
	DescriptionLike:        listReq.Description,
	QuotaPlanUnlimited:     listReq.QuotaPlanUnlimited,
	RateLimitPolicyEnabled: listReq.RateLimitPolicyEnabled,
	EntityNameLike:         listReq.EntityName,
	Page:                   &page,
	PageSize:               &pageSize,
}
if sortBy != "" {
	filter.SortBy = &sortBy
	filter.SortOrder = &sortOrder // 已归一化为小写 asc/desc
}
```

> 注意：`Key: listReq.Key` 直接复用既有 `APIKeyFilter.Key`（`newAPIKeyFilterToParam` 已将其转换为 `KeyHash` 精确哈希条件，空串也会被忽略），无需在 `APIKeyFilter` 新增重复字段；`ID`（精确等值）保持 nil，前端列的 `id` 模糊搜索走新字段 `IDLike`。`list.go` 其余部分（`FetchAPIKeyList` → `newResponse` → `CountAPIKeyList` → 组装 `pagination`）一行不改。

### 2.2 `model/api_key/api_key.go` 的 `APIKeyFilter`

只增加结构体字段（不加 `form` tag 或统一加 `form:"-"` 防未来误绑定；现有 `APIKeyFilter` 字段均无 tag，保持风格一致不加即可，因为 HTTP 入口都是显式构造 filter）：

```go
type APIKeyFilter struct {
	// ... 既有字段全部保持不变 ...
	IDLike                 *string // id LIKE 子串匹配（区别于精确等值的 ID）
	KeySuffix              *string // key_suffix 列精确等值（末尾 4 字符，非空时映射）
	DescriptionLike        *string // description LIKE 子串匹配
	QuotaPlanUnlimited     *bool   // 关联 quota_plans.unlimited（false 含 quota_plan_id IS NULL）
	RateLimitPolicyEnabled *bool   // 关联 rate_limit_policies.enabled（false 含 rate_limit_policy_id IS NULL）
	EntityNameLike         *string // 关联 entities.name LIKE 子串匹配
	SortBy                 *string // 服务端白名单排序键：id / description / enabled / create_time
	SortOrder              *string // asc / desc（小写）
}
```

- **`APIKeyParam`（响应模型）不加 `KeySuffix` 字段**：`key_suffix` 只是数据库检索辅助列，不在 `GET /api-keys` 响应 JSON 中暴露（避免 schema 变更与多余契约面）。
- 不改动 `APIKeyStorager` 接口、`APIKeyManager` 任何方法签名 → `model/` 其它调用方、8 处 `APIKeyStorager` 测试 fake、`model/imods` 导出逻辑全部零改动（InnerAPI 导出基于 `APIKeyParam` 业务字段，不含 `key_suffix`）。
- `APIKeyManager.FetchAPIKeyList` 内 `storager.FetchAPIKeyList(ctx, filter)` 原样透传新字段，过滤后仍走 `populateAssociatedDataBatch` 与 `populateQuotaBalances`，页内条数 `P` 由 DAO `LIMIT` 保证，因此 Redis 余额 MGET 仍然只针对当前页 `P` 条 key 执行。

## 3. DAO 层改动

### 3.1 为什么不能把 `map[string]interface{}` 直接传给 `internal.QueryList`

`storage/rdb/internal/dao/internal/curd.go:39-40`：

```go
func queryList(dbCtx lib.DBContexter, table string, where interface{}, rst interface{}, queryOne bool) error {
	tmp := Struct2Where(where)
```

而 `builder.go` 的 `struct2map` 只接受 struct / *struct：`structType.Kind() != reflect.Struct` 时**直接 `return nil`**。若把 `map[string]interface{}` 传进 `QueryList` / `TAPIKeyList`，`tmp` 会变成 `nil`，编译出的 SQL 变成**无 WHERE 的全表查询**（且 `product_name = 'AI_product'` 也一并丢失）。这是本方案最容易踩、后果最严重的坑，必须通过独立函数签名从类型/命名上隔离。

### 3.2 `storage/rdb/internal/dao/internal/curd.go`：新增 `QueryListMap`

复用 `queryList` 原有的 SQL 编译、`SQLRecord` 计时/日志、`scanner.Scan` 与 `ErrRecordNotFound` 语义，拆出一个直接接收 `whereMap` 与可选 `fields` 投影列的入口：

```go
func QueryList(dbCtx lib.DBContexter, table string, where interface{}, rst interface{}) error {
	return queryListMap(dbCtx, table, Struct2Where(where), nil, rst)
}

func QueryListMap(dbCtx lib.DBContexter, table string,
	whereMap map[string]interface{}, fields []string, rst interface{}) error {
	return queryListMap(dbCtx, table, whereMap, fields, rst)
}

func queryListMap(dbCtx lib.DBContexter, table string,
	tmp map[string]interface{}, fields []string, rst interface{}) error {
	build := NewSelectBuilder(table, tmp, fields)
	// 以下保持原 queryList 的 Compile / SQLRecord / scanner.Scan / ErrRecordNotFound 实现逐字不变
}
```

`QueryOne` 与 `QueryList` 对外签名保持不变（`QueryOne` 继续把 `_limit` 设为 `[]uint{0,1}` 后走同一底层函数即可），调用方零影响；`fields` 传 `nil` 时与原行为一致生成 `SELECT *`。

### 3.3 `storage/rdb/internal/dao/table_api_keys.go`

保留 `TAPIKeyList`、`TAPIKeyCount` 原签名不变（其它内部调用方与既有单测零影响），新增两个 map 入口：

```go
// TAPIKeyListByMap queries API keys with a pre-built gendry where map (including _orderby/_limit).
func TAPIKeyListByMap(dbCtx lib.DBContexter, whereMap map[string]interface{}) ([]*TAPIKey, error) {
	t := []*TAPIKey{}
	if err := internal.QueryListMap(dbCtx, tAPIKeyTableName, whereMap, nil, &t); err != nil {
		if xerror.Cause(err) == internal.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return t, nil
}

// TAPIKeyCountByMap counts rows matching whereMap, ignoring _limit and _orderby.
func TAPIKeyCountByMap(dbCtx lib.DBContexter, whereMap map[string]interface{}) (int64, error) {
	// 浅拷贝后删除分页与排序键，不修改调用方的 map
	countWhere := make(map[string]interface{}, len(whereMap))
	for k, v := range whereMap {
		if k == "_limit" || k == "_orderby" {
			continue
		}
		countWhere[k] = v
	}
	return tAPIKeyCountWhereMap(dbCtx, countWhere)
}
```

把现有 `TAPIKeyCount` 中「构造 `whereMap` 之后的部分」抽成私有函数 `tAPIKeyCountWhereMap(dbCtx, whereMap)`，让 `TAPIKeyCount`（先 `Struct2Where` 再调它）与 `TAPIKeyCountByMap` 共用同一段 `SELECT count(*)` + `SQLRecord` 指标上报代码。这样 #337 为 `TAPIKeyCount` 补的 `sql_access` Prometheus 指标在两条路径下都继续精确上报。

### 3.4 关联筛选窄 ID 预查 DAO 函数

在 `table_quota_plans.go`、`table_rate_limit_policies.go`、`table_entities.go` 各新增 1 个小函数。它们内部都调用 `internal.QueryListMap`（**不要**裸写 `QueryContext` 而不记 `SQLRecord`，避免预查 SQL 脱离 SQL 监控），传入明确的 `fields` 投影列，并处理 `ErrRecordNotFound` 为空切片：

```go
// table_quota_plans.go（quota_plans 主键 id BIGINT AUTO_INCREMENT，unlimited TINYINT(1)）
func TQuotaPlanIDsByUnlimited(dbCtx lib.DBContexter, unlimited bool) ([]int64, error) {
	rows := []struct {
		ID int64 `db:"id"`
	}{}
	err := internal.QueryListMap(dbCtx, tQuotaPlanTableName,
		map[string]interface{}{"unlimited": unlimited}, []string{"id"}, &rows)
	if err != nil && xerror.Cause(err) != internal.ErrRecordNotFound {
		return nil, err
	}
	ids := make([]int64, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	return ids, nil
}

// table_rate_limit_policies.go（表名常量以文件内既有常量名为准）
// TRateLimitPolicyIDsByEnabled(dbCtx, enabled bool) ([]int64, error)
//   fields: []string{"id"}，where: map[string]interface{}{"enabled": enabled}

// table_entities.go
// TEntityIDsByNameLike(dbCtx, namePattern string) ([]string, error)
//   struct 字段 EntityID string `db:"entity_id"`，fields: []string{"entity_id"}，where: map[string]interface{}{"name like": namePattern}
```

这样预查只 `SELECT id` / `SELECT entity_id`，不回表读取 `tpm_configs` 等 TEXT 字段，同时完整记录 SQL 指标。表名常量使用各文件既有常量（如 `tEntityTableName`，`quota_plans`/`rate_limit_policies` 的常量名以对应文件实际声明为准）。

### 3.5 gendry 条件拼装核对（已对照 `gendry@v1.7.0` 源码验证）

| 写法 | 生成 SQL 片段 | 注意事项 |
|---|---|---|
| `"id like": "%foo%"` | `id LIKE ?`（参数 `%foo%`） | gendry `Like.Build` **不自动加 `%`**，必须自己包好 `%...%` |
| `"COALESCE(quota_plan_id,0) in": []interface{}{int64(0), ...}` | `COALESCE(quota_plan_id,0) IN (?, ?, ...)` | ① 逗号后**不能有空格**：`splitKey` 按第一个空格切分字段和操作符，带空格会变成字段 `COALESCE(quota_plan_id,`；② gendry `quoteField` 原样返回字符串不加反引号，故函数表达式可正常工作；③ `id` 是 `AUTO_INCREMENT` 主键从 1 开始，`0` 永不等于真实 ID，专门代表「外键为 NULL」 |
| `"_orderby": "description DESC, inner_id ASC"` | `ORDER BY description DESC, inner_id ASC` | `_orderby` 在 `defaultIgnoreKeys` 中，不会进 WHERE；值必须由固定白名单列名拼接，禁止外部输入原文进入 |
| `"_limit": []uint{offset, pageSize}` | `LIMIT ?, ?`（gendry 编译为 offset/limit 参数） | 类型必须是 `[]uint`，长度 1 或 2 |

## 4. `storage/rdb/api_key/api_key.go` 核心设计

### 4.1 统一 WHERE 构建函数

> **实现落点说明（Phase 4 代码已按此落地）**：`storage/rdb/internal/dao/internal` 是嵌套在 `dao` 目录下的 Go `internal` 包，**只有 `storage/rdb/internal/dao/...` 子包可以 import 它**（`storage/rdb/api_key` 直接 import 会编译失败）。因此：
> - 真正操作 `internal.Struct2Where`、拼 `LIKE`/`IN`/`COALESCE`/`_orderby`/`_limit` 的逻辑放在 `dao` 包的新文件 **`storage/rdb/internal/dao/table_api_keys_where.go`**（`TAPIKeyBuildListWhere(dbCtx, baseParam *TAPIKeyParam, extra *TAPIKeyListExtraCond, withPage bool) (map[string]interface{}, bool, error)`，内部直接调用同包的 `TQuotaPlanIDsByUnlimited` 等预查函数）。
> - `storage/rdb/api_key/api_key.go` 中的包级 `buildAPIKeyListWhere(dbCtx, filter, withPage)` 只负责把 `api_key.APIKeyFilter` 转为 `newAPIKeyFilterToParam` 基础参数和 `dao.TAPIKeyListExtraCond` 并转调 DAO 函数；`FetchAPIKeyList`（`withPage=true`）与 `CountAPIKeyList`（`withPage=false`）都调它再分别传给 `dao.TAPIKeyListByMap` / `dao.TAPIKeyCountByMap`。`BackfillAPIKeySuffix` 与 `keyLast4` 放在新文件 `storage/rdb/api_key/suffix_backfill.go`（只调 `dao` 公开函数，不 import `internal`）。

列表与 `Count` 共用下面这一个包级函数（最终实现签名，返回 `whereMap` 与 `matchNone`；内部只做 filter 转换并调用 `dao.TAPIKeyBuildListWhere`）：

```go
func buildAPIKeyListWhere(dbCtx lib.DBContexter, filter *api_key.APIKeyFilter,
	withPage bool) (map[string]interface{}, bool, error)
```

由 `dao.TAPIKeyBuildListWhere` 执行的底层拼装步骤（顺序固定，作用于 `whereMap`）：

1. **基础等值条件**：storage 侧复制 `filter` 并清空 `Page`/`PageSize`（分页统一在最后由 `withPage` 写 `_limit`），调 `baseParam := newAPIKeyFilterToParam(&filterCopy)` 传给 DAO；`TAPIKeyBuildListWhere` 在 DAO 包内调 `internal.Struct2Where`（这里传入的是 `*TAPIKeyParam` struct，安全）。这自动继承 `product_name`、`enable`、`entity_id`、`unlimited_quota`、`api_key_hash`（来自 `filter.Key`）、`key_suffix`（来自 `filter.KeySuffix`，在 `newAPIKeyFilterToParam` 中做非空映射）以及既有 `ID`/`InnerID`/`QuotaPlanID`/`RouteRulesID` 精确条件。若 `whereMap == nil` 则初始化为空 map。
   - 非 HTTP 内部调用方若给 `filter.ID` 赋值，仍是精确 `id = ?`，不破坏写路径语义。
2. **本表模糊条件**（非 nil 且 `*v != ""` 才添加）：
   - `IDLike` → `whereMap["id like"] = "%" + *filter.IDLike + "%"`
   - `DescriptionLike` → `whereMap["description like"] = "%" + *filter.DescriptionLike + "%"`
3. **关联布尔筛选**（各自独立 `if extra.X != nil`，使用同一个 `dbCtx` 预查，保证列表路径下在 `AtomExecute` 事务内与主查询共享连接和快照）：
   - **`QuotaPlanUnlimited`**：
     - 预查 `TQuotaPlanIDsByUnlimited(dbCtx, *filter.QuotaPlanUnlimited)` 得 `ids`。
     - 若 `*filter.QuotaPlanUnlimited == true`：`len(ids) == 0` → 返回 `matchNone = true`（短路）；否则 `whereMap["quota_plan_id in"] = ids`（或 `[]interface{}` 由 `convertWhereMapToWhereMapSlice` 处理，`int64` 切片即可，建议直接传 `ids []int64`）。
     - 若 `*filter.QuotaPlanUnlimited == false`：构造 `vals := make([]interface{}, 0, len(ids)+1)`，先 append `int64(0)` 哨兵再 append 全部 `ids`，写 `whereMap["COALESCE(quota_plan_id,0) in"] = vals`。此时 `vals` 长度恒 ≥1（即使 `ids` 为空也含 `0`），绝不触发 gendry 空 `IN` 报错，且 SQL 等价于 `quota_plan_id IS NULL OR quota_plan_id IN (ids)`。
   - **`RateLimitPolicyEnabled`**：同理用 `TRateLimitPolicyIDsByEnabled(dbCtx, *filter.RateLimitPolicyEnabled)`：
     - `true` → `rate_limit_policy_id in` / `matchNone`；
     - `false` → `COALESCE(rate_limit_policy_id,0) in` 含哨兵 `0`。
   - **`EntityNameLike`**（非 nil 且非空串）：
     - 预查 `TEntityIDsByNameLike(dbCtx, "%"+*filter.EntityNameLike+"%")` 得 `[]string` 的 `entityIDs`。
     - `len(entityIDs) == 0` → `matchNone = true`（`entity_id in` 空集无意义）。
     - 否则 `whereMap["entity_id in"] = entityIDs`（自然排除 `entity_id IS NULL` 的未挂载 key）。
4. **排序 `_orderby`**（仅 `withPage == true` 时写入，COUNT 不需要排序）：
   - 在 `storage/rdb/api_key` 维护固定白名单映射（不 import endpoint 包，避免层级反向依赖）：

     ```go
     var apiKeyOrderByColumns = map[string]string{
         "id":          "id",
         "description": "description",
         "enabled":     "enable",
         "create_time": "created_at",
     }
     ```

   - `sortBy` 非空且命中映射（防御性非命中时回落 `inner_id`）：`dir := "ASC"`，若 `filter.SortOrder != nil && strings.ToLower(*filter.SortOrder) == "desc"` 则 `dir = "DESC"`；`whereMap["_orderby"] = col + " " + dir + ", inner_id ASC"`。
   - 否则 `whereMap["_orderby"] = "inner_id ASC"`。
5. **分页 `_limit`**（仅 `withPage == true` 且 `filter.Page != nil && filter.PageSize != nil`）：`whereMap["_limit"] = []uint{uint((*filter.Page - 1) * *filter.PageSize), uint(*filter.PageSize)}`。若传入异常负 page（内部非 HTTP 调用方），`offset` 小于 0 时钳为 0。

### 4.2 改造 `FetchAPIKeyList` 与 `CountAPIKeyList`

`storage/rdb/api_key/api_key.go` 现有两个方法签名不变，仅把内部 `newAPIKeyFilterToParam` 单点转换换成共享 builder：

- `FetchAPIKeyList`：
  1. `dbCtx, err := rpps.dbCtxFactory(ctx)`（在 `AtomExecute` 内调用时返回事务绑定的 dbCtx，关联预查与分页 SELECT 同库同事务）。
  2. `whereMap, matchNone, err := buildAPIKeyListWhere(dbCtx, filter, true)`；`err != nil` 返回 error；`matchNone` 返回空切片 `[]*api_key.APIKeyParam{}, nil`（非 nil 空切片，endpoint 和内部调用方都友好）。
  3. `list, err := dao.TAPIKeyListByMap(dbCtx, whereMap)`，随后沿用现有 `apiKeyParamToData` 循环解密/反序列化（只解密当前页 P 行，逻辑完全复用）。
- `CountAPIKeyList`（现位于该文件的 #337 实现处，先复制 filter 清 `Page/PageSize` 再调 `TAPIKeyCount`）改为：
  1. `dbCtx, err := rpps.dbCtxFactory(ctx)`。
  2. `whereMap, matchNone, err := buildAPIKeyListWhere(dbCtx, filter, false)`。
  3. `matchNone` 返回 `0, nil`；否则 `dao.TAPIKeyCountByMap(dbCtx, whereMap)`（`withPage=false` 本就不写 `_limit`/`_orderby`，`TAPIKeyCountByMap` 再剥离一次双保险）。
- `newAPIKeyFilterToParam` **保留原签名**，仅追加一段非空 `KeySuffix` 映射（`filter.KeySuffix != nil && *filter.KeySuffix != ""` 时设 `param.KeySuffix = filter.KeySuffix`）：`UpdateAPIKey`、`DeleteAPIKey` 等写路径调用方该字段均为 nil，行为不变；同时映射加在这里可让 `buildAPIKeyListWhere` 基础 `Struct2Where` 自动带上 `key_suffix = ?`，列表与 COUNT 自动同源。

### 4.3 SQL 形态示例

以 `GET /open-api/v1/api-keys?id=foo&rate_limit_policy_enabled=false&sort_by=description&sort_order=desc&page=2&page_size=20` 为例：

- 预查 1 条：`SELECT id FROM rate_limit_policies WHERE enabled = ?`（args: `false`）→ 假设返回 `[3, 7]`。
- 分页列表 SQL（示意，gendry 按 operator 与字段名排序条件）：
  `SELECT * FROM api_keys WHERE product_name = ? AND id LIKE ? AND COALESCE(rate_limit_policy_id,0) IN (?, ?, ?) ORDER BY description DESC, inner_id ASC LIMIT 20, 20`
  （参数全部走 `?` 绑定；SQL 测试断言以 SQLite/MySQL 实库返回结果与 WHERE/LIMIT/ORDER BY 关键子句存在性为主，不对片段间非关键顺序做脆弱字符串断言。）
- `COUNT(*)` SQL：与上一条**完全相同的 WHERE**（仅无 `ORDER BY` 与 `LIMIT`），返回过滤后总数。

### 4.4 `key_suffix` 表结构、写路径同步、升级脚本与启动回填

#### A. DDL 与增量升级脚本

1. **MySQL 全量 `db_ddl.sql`**（`api_keys` 建表语句内）：
   - 在 `` `api_key_hash` `` 之后加：
     `` `key_suffix` varchar(4) NOT NULL DEFAULT '' comment "API-Key明文末尾4位（用于尾号精确检索）", ``
   - 在索引区加：`INDEX idx_product_name_key_suffix (product_name, key_suffix)`（普通索引，非 UNIQUE；联合左前缀含 `product_name`，兼顾列表固定 `product_name` 条件）。
2. **SQLite 全量 `db_ddl_sqlite.sql`**：
   - 在 `api_key_hash TEXT NOT NULL DEFAULT '',` 后加：`key_suffix TEXT NOT NULL DEFAULT '',`
   - 在其它 `api_keys_*` 索引语句处加：`CREATE INDEX api_keys_product_name_key_suffix ON api_keys (product_name, key_suffix);`
3. **新增 `database/db_ddl_upgrade_key_suffix.sql`**（对齐 `db_ddl_upgrade_to_0.0.11.sql` 头部注释规范，注明备份、非幂等跳过重复列报错）：
   - MySQL 段：
     ```sql
     ALTER TABLE `api_keys`
       ADD COLUMN `key_suffix` varchar(4) NOT NULL DEFAULT '' COMMENT 'API-Key明文末尾4位（用于尾号精确检索）',
       ADD INDEX `idx_product_name_key_suffix` (`product_name`, `key_suffix`);
     ```
   - SQLite 段（注释块或独立段落标明，勿与 MySQL `ALTER ... ADD INDEX` 混跑在同一 mysql 客户端会话）：
     ```sql
     -- ALTER TABLE api_keys ADD COLUMN key_suffix TEXT NOT NULL DEFAULT '';
     -- CREATE INDEX api_keys_product_name_key_suffix ON api_keys (product_name, key_suffix);
     ```
     也可拆成两个文件或两个独立可执行段落，实施时选仓库可读性最好的形式（如 `database/db_ddl_upgrade_key_suffix_mysql.sql` 与 `_sqlite.sql` 两个文件更清晰，任选其一并在 `upgrade.md` 写清路径）。**脚本只加列加索引、绝不做 `UPDATE ... RIGHT(api_key,4)` 回填**（`api_key` 是密文）。
4. **同步更新 `docs/zh_cn/upgrade.md`**：写明先执行升级脚本、再启动新二进制自动回填，以及 `update_time` 首次回填刷新的说明。

#### B. DAO 结构体与查询映射

`storage/rdb/internal/dao/table_api_keys.go`：

- `TAPIKey` 增加：`KeySuffix string \`db:"key_suffix"\``。
  - 已核对 gendry `scanner.bind`（`scanner.go:252-280`）：它遍历 struct 字段去 `result[tagName]` 找值，不遍历列名，因此即便不加字段旧二进制 `SELECT *` 也不会报错；加上字段便于显式扫描与测试读取。`apiKeyParamToData` **不**把 `KeySuffix` 赋给 `APIKeyParam`（响应 JSON 无此字段）。
- `TAPIKeyParam` 增加：`KeySuffix *string \`db:"key_suffix"\``。
  - `Struct2Assign` 对 nil 指针字段自动跳过 → `TAPIKeyUpdate` 在 `KeySuffix == nil` 时不会更新该列；`Struct2Where` 对非 nil 指针生成 `key_suffix = ?`。
- `TAPIKeyList` / `TAPIKeyCount` / `TAPIKeyCreate` / `TAPIKeyUpdate` 签名全部不变。

#### C. 写路径同步（创建、完整/部分更新、Key 轮换）

在 `storage/rdb/api_key/api_key.go` 新增小工具：

```go
// keyLast4 返回明文字符串的最后 4 个字节；不足 4 字节时返回全部，空串返回 ""。
func keyLast4(plain string) string {
	if len(plain) >= 4 {
		return plain[len(plain)-4:]
	}
	return plain
}
```

修改 `newAPIKeyDataToParam(param *api_key.APIKeyParam)`（**必须用加密前的明文 `*param.Key` 计算，不能用 `encKey`**）：

```go
var key, keyHash, keySuffix *string
if param.Key != nil && *param.Key != "" {
	encKey, err := stateful.EncryptIfEnabled(*param.Key)
	if err != nil {
		return nil, fmt.Errorf("api_key %v: encrypt: %v", param.ID, err)
	}
	key = lib.PString(encKey)
	keyHash = lib.PString(xcrypto.KeyHash(*param.Key))
	keySuffix = lib.PString(keyLast4(*param.Key))
}
// 返回的 TAPIKeyParam 中带上 KeySuffix: keySuffix
```

效果核对：
- **创建 / 携带 Key 的更新**：`param.Key` 非空 → `Key`、`KeyHash`、`KeySuffix` 三列同事务同源写入。
- **`UpdateAPIKey` 部分更新（只改 description/enabled 等，`param.Key == nil`）**：`data.KeySuffix` 为 nil → `internal.Update` 的 `Struct2Assign` 跳过 nil 字段 → **`key_suffix` 列原值保留不被清空**（与 `KeyHash` 现有保护完全一致）。
- **Key 重加密 sweep（reencrypt）**：重加密只改信封不改明文，现有 `key_suffix` 明文尾 4 无需变化；若重加密路径内部调用了携带 `param.Key` 的 `UpdateAPIKey`，也会写入相同 suffix，结果一致。

#### D. 启动自动回填 `BackfillAPIKeySuffix`

在 `storage/rdb/api_key/api_key.go`（或同包新文件 `suffix_backfill.go`，新文件需带 License 头）新增导出函数，显式接收 `dbCtxFactory`（方便 SQLite 单测注入，不硬编码全局容器）：

1. DAO 窄列游标查询函数（放 `table_api_keys.go`，用 `QueryListMap` 的 `fields` 参数只查 3 列，避免拉回大字段/关联）：

```go
func TAPIKeyListPendingKeySuffix(dbCtx lib.DBContexter, lastInnerID int64, batchSize uint) ([]*TAPIKey, error) {
	rows := []*TAPIKey{}
	whereMap := map[string]interface{}{
		"inner_id >": lastInnerID,
		"key_suffix": "",
		"_orderby":   "inner_id ASC",
		"_limit":     []uint{batchSize},
	}
	err := internal.QueryListMap(dbCtx, tAPIKeyTableName, whereMap,
		[]string{"inner_id", "api_key", "key_suffix"}, &rows)
	if err != nil {
		if xerror.Cause(err) == internal.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return rows, nil
}
```

2. Storage 回填主循环（按 `inner_id` 主键游标推进，不用 OFFSET，更新行后游标也不会漏扫后续行）：

```go
func BackfillAPIKeySuffix(ctx context.Context, dbCtxFactory lib.DBContextFactory, batchSize int) (int64, error) {
	if batchSize <= 0 {
		batchSize = 200
	}
	dbCtx, err := dbCtxFactory(ctx)
	if err != nil {
		return 0, err
	}
	var lastInnerID int64
	var updated int64
	for {
		rows, err := dao.TAPIKeyListPendingKeySuffix(dbCtx, lastInnerID, uint(batchSize))
		if err != nil {
			// 缺列（未执行升级 SQL）或连接异常都在这里暴露；提示中包含明确的升级脚本路径
			return updated, fmt.Errorf("key_suffix backfill query failed (if key_suffix column is missing, run database/db_ddl_upgrade_key_suffix.sql before starting ai-gateway-api): %w", err)
		}
		if len(rows) == 0 {
			return updated, nil
		}
		for _, row := range rows {
			lastInnerID = row.InnerID // 游标始终单调推进，即使病态空 Key suffix 仍为空也不会死循环
			plain, err := stateful.DecryptIfEnabled(row.Key)
			if err != nil {
				return updated, fmt.Errorf("api_key %s: decrypt for key_suffix backfill: %w", row.ID, err)
			}
			suffix := keyLast4(plain)
			if suffix == "" {
				continue // 空明文病态行跳过更新（不触发无意义 UPDATE），游标已推进
			}
			// 按主键 inner_id 更新；不设置 UpdatedAt 字段，交由两库各自数据库默认机制维护 updated_at
			if _, err := dao.TAPIKeyUpdate(dbCtx,
				&dao.TAPIKeyParam{KeySuffix: lib.PString(suffix)},
				&dao.TAPIKeyParam{InnerID: &row.InnerID}); err != nil {
				return updated, fmt.Errorf("api_key %s: update key_suffix: %w", row.ID, err)
			}
			updated++
		}
		if len(rows) < batchSize {
			return updated, nil
		}
	}
}
```

3. **幂等、续跑与失败语义**：
   - `WHERE key_suffix = ''` 让已回填行不再命中；进程在第 N 批崩溃后重启，从未回填的 `inner_id` 继续补齐。
   - 每行 UPDATE 自身原子；回填在对外 HTTP 监听前单进程执行，不与新请求并发写冲突。
   - 解密失败或更新失败立即返回错误 → `main.go` fail-fast 退出，避免带着部分脏数据接客（不像 Redis 余额可降级，密钥/检索辅助数据写入错误属于 schema/数据不一致问题）。
   - 首次查询 `key_suffix` 列不存在时（MySQL Error 1054 / SQLite `no such column`），即使在 0 行的新库上 MySQL/SQLite 也会在 SQL 编译/执行阶段报错，因此空表也能可靠拦截「漏跑 DDL」，错误消息自带升级脚本路径。

4. **`main.go` 挂载点**（`rdb.Init()` 与 `CheckSecretAtRest()`、`CheckEncryptedColumnTypes()` 之后，`serverStartUp()` 之前）：

```go
if _, err := apiKeyStorage.BackfillAPIKeySuffix(context.Background(), stateful.NewBFEDBContext, 200); err != nil {
	stateful.Exit("BackfillAPIKeySuffix", err, -1)
}
```

   （`main.go` 新增 import：`"context"` 和 `apiKeyStorage "github.com/rainway-ai-gateway/ai-gateway-api/storage/rdb/api_key"`；`stateful.NewBFEDBContext` 即 `rdb.Init()` 给 `NewAPIKeyStorager` 用的同一个 `lib.DBContextFactory`，见 `stateful/container/rdb/components.go:103,145`。）

5. **无待回填行的常态启动开销**：仅执行 1 条 `SELECT inner_id, api_key, key_suffix FROM api_keys WHERE inner_id > 0 AND key_suffix = '' ORDER BY inner_id ASC LIMIT 200`（`key_suffix` 联合索引或主键索引扫描，无匹配时毫秒级返回），不更新任何行、不改 `updated_at`。

#### E. 滚动升级与回滚二进制兼容（已核对源码）

- **旧二进制跑在已加列的新表上**：`SELECT *` 返回的 `key_suffix` 在 gendry `scanner.bind` 中按 struct 字段匹配、自动忽略；旧 `TAPIKeyParam` 无 `KeySuffix` 字段，`INSERT` 走列默认值 `''`、`UPDATE` 不动该列 → **旧二进制可正常读写**（前提是保留新列不 DROP）。
- **滚动升级窗口**：若灰度期间旧实例新建了 Key，其 `key_suffix` 暂为 `''`，尾号搜索暂时查不到这 1~N 把新建 Key（老存量已全部在首个新实例启动时填好）。所有实例切到新版本后，**重启任一/全部新实例**即可再跑一次幂等回填补齐灰度窗口数据（也可在全部切完后再滚动重启一次，秒级完成）。

## 5. 索引、事务与性能核对

| 查询 | 索引与开销依据 |
|---|---|
| 基础过滤 `product_name = ?` + `LIMIT` | 走 `idx_product_name`；默认 `ORDER BY inner_id ASC` 在 `product_name` 为单一固定值 `'AI_product'` 时 InnoDB 回表主键有序扫描，基本无额外排序开销 |
| `key` 精确匹配 | `api_key_hash` 有 `uk_api_key_hash` 唯一索引，直接等值命中，无需扫描全表 |
| `key_suffix` 尾号匹配 | 走新增普通联合索引 `(product_name, key_suffix)`（`product_name` 恒有值 + `key_suffix = ?` 双等值前缀），直接索引定位候选行，不预查、不回全表；非唯一索引允许同尾多行命中 |
| `id LIKE` / `description LIKE` | 前导 `%` 走 B-tree 范围扫描不适用，在 `product_name` 索引范围内做过滤；只把命中当前页 `LIMIT` 的 `P` 行交回应用层解密，不做全量物化。单账号 API Key 规模（千~万级）下开销远低于 #337 修复前的 `4N` 关联查询 |
| 关联预查 `quota_plans.unlimited` / `rate_limit_policies.enabled` / `entities.name LIKE` | 预查只取 ID 列（`SELECT id` / `SELECT entity_id`），不读 TEXT/JSON 大字段，不做 N+1；`entities.name` 无索引但 Entity 表为小配置表，单次 `LIMIT` 主查询前最多执行 3 次 |
| 主查询 `IN` 条件大小 | 关联表 ID 数量通常很小；极端情况下若某类计划/策略 ID 数超过数千，可在后续加分块或子查询优化，本期以窄 ID 列表 + `IN` 为主（gendry `IN` 参数化展开无 SQL 注入风险，MySQL `max_allowed_packet` 与 SQLite 变量上限（默认 32766）在常规规模下均充裕；若需防御性上限，可在预查后对 `ids` 超过 10000 个时返回明确错误或在代码注释中说明边界，避免静默截断） |
| 事务一致性 | 列表的分页 SELECT 与关联 ID 预查都在 `FetchAPIKeyList` 既有 `txn.AtomExecute` 的 `dbCtx` 下执行，快照一致；`COUNT(*)` 与列表非同一事务的瞬时差沿用 #337 已接受的最终一致语义 |

## 6. 前端详细改动参考（`ai-gateway-web`，**不在本次代码修改范围内**）

> **重要说明**：按用户明确要求，本次只修改 `ai-gateway-api` 代码，**未修改 `ai-gateway-web` 仓库任何文件**。本节内容作为后续前端单独迭代时的实施方案参考保留；在后端单独上线、前端尚未改造期间，后端新参数对直接调用 API 的客户端完全可用，控制台 UI 仍维持原有 `client-filter` 当页筛选行为。

### 6.1 `src/components/table/pageTable.vue`（3 处小改）

1. **`sortChange(data)`（现 `:575-626`）**：保留函数开头对 `activeSortKey` / `activeSortOrder` 的更新（`:577-583`），紧接着插入服务端分支并提前 return：

   ```js
   if (this.serverPagination && !this.clientFilter) {
       this.$emit('on-sort-change', {
           key: data && data.key ? data.key : '',
           order: data && data.order ? data.order : 'normal'
       });
       return;
   }
   ```

   放在 `if (data.order === 'normal')` 本地处理块之前，保证取消排序（`normal`）也能通知父组件重新拉取默认顺序。此改动同时让已写了 `@on-sort-change` 但此前收不到事件的 `Security`（`onSortChange` 已实现 `{key, order}` 处理，`Security/index.vue:529-542`）和 `ModelPrices`/`OperationLogs` 行为变为真实可用：其中 `Security` 列头若原本就标了 `sortable: 'custom'` 且后端已支持 `sort_by`，此前本地排序只是掩盖了问题，本次顺带恢复正常服务端排序（实施时顺手在 PR 描述中提示该连带正面影响，回归 `Security` 列表排序用例即可）。

2. **`clearSearchConditions()`（现 `:418-427`）**：清理列 `searchValue`、`searchMessage`、`filterMessage` 后按模式分支：

   ```js
   clearSearchConditions() {
       this.columns.forEach(item => {
           if (item.searchable) {
               item.searchValue = null;
           }
       });
       this.searchMessage = {};
       this.filterMessage = {};
       if (this.serverPagination && !this.clientFilter) {
           // 本地展示直接回退为当前 tableData，由父组件决定是否重新拉取
           this.showTableData = cloneDeep(this.tableData || []);
           this.cloneShowData = cloneDeep(this.showTableData);
           this.handlePageData(this.showTableData, this.page);
           this.$emit('on-search-change', {});
           return;
       }
       this.applyLocalFilter();
   }
   ```

   > 约定：`pageTable.clearSearchConditions` 在服务端模式下**只清搜索条件（同时清空组件内 `activeSortKey`/`activeSortOrder` 跟踪值）并 emit 一次 `on-search-change`（`{}`）**，不 emit `on-sort-change`；排序参数的清除与状态重置统一由 `ApiKeyList.resetTableSearch` 完成。这样每次重置恰好触发一次列表请求。

3. **`searchTable`**：逻辑本身无需改（`serverPagination && !clientFilter` 已派发 `on-search-change`）。页码重置由父组件 `onSearchChange` 设 `this.page = 1` 后通过 `currentPage` prop watcher（`:320-325`）同步回 `this.page.currentPage` 与 `showCurrentPage` 完成。

### 6.2 `src/modules/APIKey/components/ApiKeyList.vue`

1. **模板（`:27-36`）**：删除 `client-filter` 属性，增加事件监听：

   ```html
   <pageTable
     ref="pageTable"
     :tableData="tableData"
     :columns="columns"
     :loading="tableLoading"
     :total="total"
     :server-pagination="true"
     :current-page="page"
     :page-size="pageSize"
     @on-page-change="onPageChange"
     @on-search-change="onSearchChange"
     @on-sort-change="onSortChange"
     @on-row-click="onView"
   />
   ```

2. **列定义（`columns`）调整汇总**：

   | 列 `key` | `searchable` | `sortable` | 说明 |
   |---|---|---|---|
   | `id` | `true`（不变） | `'custom'`（不变） | 发 `id` 模糊参数 |
   | `key` | `true`（不变） | 删除 `sortable: 'custom'` | 输入**恰好 4 个字符**时发 `key_suffix`（尾号精确匹配），否则发 `key`（完整 Key 精确匹配）；列旁或 i18n 提示「输入末尾 4 位或完整 Key」（不强改 `pageTable` 的 placeholder 接口，可用列标题旁 `title`/提示图标或表上方说明文字实现） |
   | `description` | `true` | `'custom'`（不变） | 发 `description` 参数 |
   | `enabled` | `true`（select） | `'custom'`（不变） | 发 `enabled=true/false` |
   | `quota_plan_unlimited` | `true`（select） | 删除 `sortable` | 发 `quota_plan_unlimited=true/false`（与后端关联计划参数同名） |
   | `quota_plan_used` | **改为 `false`** | 删除 `sortable` | Redis 实时用量列，不支持全局筛选/排序，只展示 |
   | `rate_limit_policy_enabled` | `true`（select） | 删除 `sortable` | 发 `rate_limit_policy_enabled=true/false` |
   | `entity_name` | `true`（不变） | 删除 `sortable` | 发 `entity_name` 参数 |

   > 除 `key` 列需按输入长度在 `key` / `key_suffix` 间分流外，其余保留 `searchable` 的列其 `column.key` 与 HTTP Query 参数名完全一致（`id`、`description`、`enabled`、`quota_plan_unlimited`、`rate_limit_policy_enabled`、`entity_name`），直接在 `buildListParams` 展开后处理 `key` 即可。`pageTable` 对空字符串/`null`/`undefined` 已自动从 `filters` 删除（`searchTable:394-401`），select 返回的 `'true'`/`'false'` 字符串经 axios 序列化为 `enabled=true`/`enabled=false`，后端 `*bool` 可正常解析。

3. **data / methods 改动骨架**：

   ```js
   data() {
       return {
           // ...
           page: 1,
           pageSize: 20,
           total: 0,
           searchParams: {},
           sortBy: '',
           sortOrder: '',
           fetchSeq: 0, // 非必须但推荐，防乱序响应覆盖
       };
   },
   methods: {
       buildListParams() {
           const params = {
               page: this.page,
               page_size: this.pageSize,
               ...this.searchParams
           };
           // key 列分流：恰好 4 个字符按尾号精确查，其余按完整 Key 精确查（避免与 key_suffix 互斥同传）
           const rawKey = params.key;
           delete params.key;
           if (rawKey !== undefined && rawKey !== null && String(rawKey) !== '') {
               const keyText = String(rawKey);
               if (keyText.length === 4) {
                   params.key_suffix = keyText;
               } else {
                   params.key = keyText;
               }
           }
           if (this.sortBy) {
               params.sort_by = this.sortBy;
               params.sort_order = this.sortOrder || 'asc';
           }
           return params;
       },
       onSearchChange(filters) {
           this.searchParams = { ...(filters || {}) };
           this.page = 1;
           this.fetchData();
       },
       onSortChange(sortInfo) {
           const key = sortInfo && sortInfo.key;
           const order = sortInfo && sortInfo.order;
           const allowed = ['id', 'description', 'enabled'];
           if (!key || order === 'normal' || allowed.indexOf(key) === -1) {
               this.sortBy = '';
               this.sortOrder = '';
           } else {
               this.sortBy = key;
               this.sortOrder = order === 'desc' ? 'desc' : 'asc';
           }
           this.page = 1;
           this.fetchData();
       },
       resetTableSearch() {
           this.searchParams = {};
           this.sortBy = '';
           this.sortOrder = '';
           this.page = 1;
           const table = this.$refs.pageTable;
           if (table && table.clearSearchConditions) {
               table.clearSearchConditions(); // 同步 emit 一次 on-search-change({}) → onSearchChange 调唯一一次 fetchData
           } else {
               this.fetchData();
           }
       },
   }
   ```

   `addReq` / `updateReq` / `confirm` 三个成功回调里删除 `this.resetTableSearch()` 后面紧跟的 `this.fetchData()`，只保留 `this.resetTableSearch()`（排序状态与 `sortBy/sortOrder` 已在 `resetTableSearch` 里同步清空，不依赖 `clearSearchConditions` 再发排序事件，因此整个重置过程**恰好只发 1 次列表请求**）。另外可在 `fetchData` 成功回调里加一行轻量保护：若当前页因删除最后一条导致 `list.length === 0 && this.page > 1`，则令 `this.page -= 1` 再拉一次（既有边界问题，顺手收敛，不强制）。

4. **请求竞态保护（推荐）**：`fetchData` 内递增 `const seq = ++this.fetchSeq`，在 `.then` 中若 `seq !== this.fetchSeq` 直接 return（不更新 `tableData`/`total`，但注意 `.finally` 只在最新 seq 时关闭 `tableLoading`）。

## 7. 测试方案

### 7.1 单元测试（`ai-gateway-api`）

1. **Endpoint `endpoints/openapi_v1/api_key/list_test.go` 增补**：
   - 新参数绑定与透传：替换 `container.APIKeyManager` 为计数/捕获 filter 的 mock（沿用现有测试替换 container 单例的方式），传齐全部新参数，断言 `APIKeyFilter` 各新字段（含 `Key` 复用、`ID` 仍为 nil、`IDLike` 有值、`Page/PageSize` 已解析）正确传入。
   - 422 校验表驱动用例：`id`/`key`/`description`/`entity_name` 超长；`key_suffix` 长度 3/5/多字节超长、含空格/制表/换行（如 `"ab d"`、`"abcd "`）；`key` 与 `key_suffix` 同时非空（合法 4 位与完整 Key 组合也须 422）；`sort_by` 非白名单（含 `api_key`、`quota_plan_used`、SQL 注入串 `id desc; DROP TABLE api_keys--`）；`sort_order=up`；仅传 `sort_order=desc` 无 `sort_by`；合法边界（`key_suffix=3m7p` 正常透传、空串 `key_suffix=` 忽略不报错、`sort_order=DESC` 归一为 `desc`、`sort_by` 不传 `sort_order` 默认 `asc`）。
   - 只读角色：过滤条件（含 `key_suffix`）正常下发且返回 `list` 中 `key` 仍为 `xmask.Secret` 掩码（不泄露明文），响应 JSON **不含** `key_suffix` 字段。
2. **Storage 与 DAO 测试 `storage/rdb/api_key/api_key_test.go`（SQLite 实库，沿用包内既有 testutil；先把 `:44` 内嵌 `CREATE TABLE api_keys` 补上 `key_suffix` 列定义）**：
   - **防 map 丢条件回归**：`TAPIKeyListByMap` 带 `product_name` + `id like` 条件时只返回匹配行；`TAPIKeyCountByMap` 在 `whereMap` 含 `_limit`/`_orderby` 时仍返回全量过滤条数且不报错。
   - `id` / `description` 模糊匹配：子串命中与非命中区分、空串忽略不过滤、多个条件与 `enabled`/`entity_id` 组合取 AND、`total` 与翻页并集一致。
   - `key` 参数：完整 Key 在 `stateful.EncryptIfEnabled` 加密态存储下通过哈希精确命中 1 条（密文列不被 LIKE 误匹配），部分 Key 片段、错误 Key 不命中（`total=0`），空串忽略不过滤。
   - `key_suffix` 查询与写入同步：创建多把不同 `key_suffix` 及**同尾 4 不同前缀**的 Key（直接 SQL 造 `key_suffix` 或调 `CreateAPIKey`），断言 `Filter.KeySuffix` 返回全部同尾候选、`total` 与列表条数一致且响应参数 `APIKeyParam` 无多余字段；`key` 与 `key_suffix` 之外的 `enabled` 等条件组合取 AND；空串 `KeySuffix` 不过滤（不会把存量 `''` 行搜出来）。**部分更新保护**：只更新 `Description`（`param.Key=nil`）后 `key_suffix` 原值不变；显式更新 `param.Key` 为新值后 `key_suffix` 同步变为新 Key 尾 4。
   - `BackfillAPIKeySuffix` 启动回填（用内存 SQLite 建含 `key_suffix` 的表与不含该列的表两套）：
     - 混合插入密文（`EncryptIfEnabled` 后）与历史明文 `api_key` 行、`key_suffix` 全为 `''`（含跨多批如 205 行、`batchSize=50`），调回填后断言全部 `key_suffix` 等于各自明文尾 4，且 `?key_suffix=` 过滤立即可搜到全部目标行；断言 `create_time` 与 `api_key` 密文/明文列值未被改写；**重复执行第 2 次**返回 `updated=0`（幂等）且结果不变；
     - 混有一把明文长度 <4 的病态短行 → 回填正常返回不死循环（游标推进）；
     - 混有一行非法密文（`enc$v1$` 坏 payload）→ 返回解密错误、不静默跳过；
     - 在**不含 `key_suffix` 列**的表上调回填 → 返回 error 且错误消息包含 `db_ddl_upgrade_key_suffix.sql`（模拟漏跑升级 SQL 的 fail-fast）。
   - 关联筛选：
     - `quota_plan_unlimited=true` 只返回挂 `unlimited=true` plan 的 key；
     - `quota_plan_unlimited=false` 返回挂 `unlimited=false` plan **以及 `quota_plan_id IS NULL`** 的 key；
     - `rate_limit_policy_enabled=true/false` 同理验证 `rate_limit_policy_id IS NULL` 包含在 `false` 中；
     - 预查集为空时：`true` 走 `matchNone` 返回空列表和 `total=0` 且不报错（无 `IN ()` SQL 错误）；`false` 正常返回仅 `IS NULL` 的行；
     - `entity_name` 模糊命中挂载对应 Entity 的 key，未挂载（`entity_id NULL`）不命中；预查 `entityIDs` 为空返回空结果。
   - 组合条件：`id`/`description` 模糊条件 + `rate_limit_policy_enabled=false`（含 `COALESCE`）+ `entity_name` 同时传，确认各条件按 AND 正确组合、互不覆盖。
   - 排序：对 `id`、`description`、`enabled` 正/倒序断言 SQL 层顺序；大量同值行（如 25 条 `enabled=true`）`page_size=10` 连翻 3 页，合并 25 个 `id` 无重复无遗漏；默认无 `sort_by` 按 `inner_id ASC` 返回。
3. **`internal` DAO 单测**：为 `QueryListMap` 补测试（含 `fields` 传 `[]string{"id"}` 与 `nil` 两种情况），断言 SQL 含预期 `WHERE` 且空结果返回 `ErrRecordNotFound` 语义不变。
4. **回归既有测试**：`go test ./model/api_key/... ./storage/rdb/... ./endpoints/openapi_v1/api_key/...` 及全量 `go test ./...`；因接口与签名未变，原有 fake 与 #337 的批量/计数单测（含 `AK-2-012` SQL 计数测试无筛选路径仍应为 6 条 SQL）应原样通过。

### 7.2 集成测试（`ai-gateway-api/test/integration/tests/api_key/list/`）

在 `test/integration/tests/api_key/design.md` 按 `ai-gateway-api-integration-test-design` 规范登记新编号（如 `AK-2-014` 起，实际编号以实施时该文件最大编号顺延），建议覆盖：

| 场景 | 关键断言 |
|---|---|
| 跨页模糊搜索与 `total` 口径 | 独立 Entity 下创建 35 个 key（`id` 或 `description` 含特定标记的数据只分布在默认顺序的第 2~3 页），分别用 `id`、`description` 参数搜索：第 1 页 `total` 等于全部命中数而非 20；遍历所有页收集 `id` 集合与创建期望集合 `ElementsMatch`；不带过滤时的 `total` 与带过滤时对比正确 |
| 列筛选组合与关联 `false` 含 NULL | 同一 Entity 下混合挂载/不挂载 plan、启用/未启用限流策略的 key；验证 `enabled`、`quota_plan_unlimited=false`、`rate_limit_policy_enabled=false` 及与 `id`/`description` 模糊组合时的 `list` 与逐页 `total` 一致，无计划/无策略行正确落入 `false` |
| Key 精确匹配与密文隔离 | 开启加密配置（如集成环境默认开启）下用完整 Key 查 `?key=` 命中 1 条且响应 `key` 等于明文（管理员）/掩码（只读）；用 Key 的中间 6 位查 `?key=` 返回 `total=0` |
| `key_suffix` 尾号跨页检索与角色一致 | 创建多把已知完整 Key（其中 2~3 把尾 4 相同、另有一些尾 4 不同，放在多页场景）：`?key_suffix=<尾4>` 第 1 页 `total` 等于同尾总数（验证可能 >1），翻完所有页收集的明文 `key` 集合与期望同尾集合 `ElementsMatch`；只读 Token 用相同 `key_suffix` 查询返回相同 `id` 集合但 `key` 字段全为 `xmask.Secret` 掩码；响应 JSON 键集合不含 `key_suffix` |
| `key_suffix` 负向矩阵与拒绝后无副作用 | `key_suffix=abc`（短）、`abcd `（含空白/超字节）、`key` 与 `key_suffix` 同传非空 → 全部 **422**，且 `ErrMsg` 归因字段清晰；每次 422 后不带条件 GET `/api-keys` 回读，断言 `total` 与列表内容与请求前一致（零变更，对齐 integration-test-design 检查项 #3/#4） |
| 服务端排序跨页稳定 | 创建 25 个 `description` 有重复值交错的 key，分别按 `id`/`description` `asc`/`desc` 翻 3 页，验证页内有序、跨页合并全集无重无漏；`sort_by=quota_plan_used` / `sort_order=desc` 单独传返回 422 |
| 性能计数不回退 | 无筛选请求仍保持每次列表 1 分页 SELECT + 1 COUNT + ≤4 关联 IN + 1 MGET（已由既有 `AK-2-012`/`AK-2-013` 验证）；带关联筛选时列表与 COUNT 各执行 1 次预查（每类每请求共 2 次），SQL 增量严格固定且与 `page_size` 无关（由 `AK-2-022` 断言预查增量 `2*K` 且 `page_size=1` 与 `20` 相等） |

> 注：上表为 Phase 6 前的初步测试设想，最终落地的正式用例编号、步骤与断言以 `test/integration/tests/api_key/design.md` §7.4.15~7.4.24（`AK-2-014`~`AK-2-022`）及 `server_filter_test.go` 实现为准（最终用例全部实现并通过，详见 §10）。

### 7.3 前端联调验收清单

1. 造 >40 个分布在第 2、3 页的 `id`/`description`/Key，在第 1 页列搜索框输入关键字，确认发起带对应 Query 参数的 `GET /api-keys` 且页码重置为 1，返回跨页匹配结果与 `total`。`key` 列输入 4 位尾号（如 `3m7p`）确认请求只带 `key_suffix=3m7p`（不带 `key`），返回同尾候选；输入完整 Key 确认只带 `key=`。
2. 在第 2 页执行新的列筛选或切换排序，确认页码重置为 1 而不是停留在第 2 页。
3. 排序状态切到 `asc`/`desc`/`normal` 三态，确认 `normal` 时请求不再携带 `sort_by`/`sort_order` 且列表恢复默认顺序；`quota_plan_used`、`key` 等已关闭排序的列头不再出现排序箭头。
4. 保持筛选条件翻页，确认每页请求都带相同筛选参数且 `total` 不变；翻页途中快速改筛选时旧响应不覆盖新结果。
5. 设置筛选后执行新增/编辑/删除成功，确认列表自动刷新为未过滤状态、筛选输入框清空、排序箭头复位，且浏览器 Network 面板中只发出 **1** 次列表 GET 请求。

## 8. 备选方案评估

| 方案 | 做法 | 结论 |
|---|---|---|
| A（采纳） | 后端新增 7 个列级筛选参数（含 `key` 完整精确与 `key_suffix` 尾 4 精确，不含 `keyword`）+ `sort_by`/`sort_order` 白名单 + `COALESCE` 关联筛选；`api_keys` 增量加 `key_suffix` 明文列与普通索引 + 启动幂等回填；前端去 `client-filter`、修 `pageTable` 排序事件与清空逻辑、`key` 框按长度 4 分流 | 彻底修复 issue 的搜索/筛选/排序三项当页局限，并让只读角色也能按页面可见尾号搜 Key；列表查询仍常数级 SQL，InnerAPI 导出与 BFE 数据面不变，`APIKeyStorager` 签名零改动 |
| B | 只加跨字段 `keyword` 参数，前端列筛选仍用 `clientFilter` 搜当前页 | 用户搜 `id`/`description` 列依然只搜当前页，只修了一半；`keyword` 框前端当前并不存在，体验割裂，否决 |
| C | `key` 参数支持 Key 子串模糊：后端拉出候选再逐行 `DecryptIfEnabled` 后内存匹配 | 破坏分页 `LIMIT`/`COUNT(*)` 下推，需全量拉取解密全部 N 行，性能随 N 线性恶化（正是 #337 刚消除的问题），且明文搜索内存驻留面变大；否决。Key 仅支持完整精确哈希匹配 |
| D | 给 `api_keys` 新增 Key 前缀列（如前 8 位）以支持 Key 前缀搜索 | 前缀列本身与尾号列技术成本相近，但产品评审已明确诉求为**尾号**检索（且 `xmask` 掩码保留的首 4/首 2 位与尾 4 配合已足够识别），本期不额外加前缀列避免多余存储列；若后续有前缀诉求可复用本次同套回填与升级模式 |
| E-suffix | 尾号不建列，用全 Key 哈希列 `api_key_hash` 或密文 `RIGHT(api_key,4)` 匹配尾号 | 密码学 HMAC 雪崩效应导致全 Key 哈希不含任何明文尾号信息；密文尾与明文尾无关。**密码学上不可行**，必须单独物化尾号列（或哈希尾号列） |
| E | 所有列（含 `quota_plan_used`、`entity_name` 等关联/Redis 列）都做服务端排序（SQL JOIN 或全量拉取后内存排序） | `quota_plan_used` 在 Redis，内存全局排序仍需全量拉 key + 全量 MGET；关联列 JOIN 排序需改 DAO 单表 SelectBuilder 体系且跨 MySQL/SQLite 方言风险高。本期按「展示列不承诺全局排序就不显示排序入口」收敛，更诚实可用 |
| F | `false` 关联筛选用多个 `_or` 嵌套 + 笛卡尔积展开组合多组 OR | gendry map 每层只有一个 `"_or"` 键，多组 OR 叠加需做布尔分配律展开（最多 12 个分支），SQL 冗长难读；`COALESCE(col,0) IN (0,...)` 单条件即可表达且参数化，明显更简洁可靠 |
| G | 只在前端保留 `client-filter` 并加「仅筛选当前页」提示，不改后端 | 未解决 issue 的核心诉求「跨页搜不到其他页的 key」，只能作为后端未上线前的临时过渡文案，不作为最终修复 |

## 9. 实施顺序与验证命令

实施顺序建议：

1. 后端：DAO `internal.QueryListMap` 与 3 个窄预查函数 → `TAPIKeyListByMap`/`TAPIKeyCountByMap` → `storage/rdb/api_key` 统一 WHERE 构建与 `FetchAPIKeyList`/`CountAPIKeyList` 接入 → `model/api_key` `APIKeyFilter` 字段 → `endpoints/openapi_v1/api_key/list.go` 参数与校验。
2. 后端单测 + SQLite 集成测试通过后，更新 `api-keys.md` 与相关 `sys-design` 文档（见 `change-summary.md` §8）。
3. 前端：本次按用户要求**不改前端代码**；§6 前端改造仅作后续前端迭代的参考方案。本次验证范围以 `ai-gateway-api` 后端单测、集成测试与直接 HTTP 调用的参数矩阵为准（可另记录「旧前端仍 `client-filter` 当页筛选」为已知现状而非本次后端缺陷）。

验证命令参考（Windows Git Bash 无 `make` 时用等价 `go test`，与 #337 记录一致）：

```bash
cd ai-gateway-api
go build ./...
go vet ./model/api_key/ ./storage/rdb/api_key/ ./storage/rdb/internal/dao/... ./endpoints/openapi_v1/api_key/
go test ./model/api_key/ ./storage/rdb/api_key/ ./storage/rdb/internal/dao/... ./endpoints/openapi_v1/api_key/ -count=1
go test ./model/... -count=1 -coverprofile=/tmp/model_coverage.out
# 覆盖率核对 ≥70% 后删除临时文件 /tmp/model_coverage.out
go test ./... -count=1 -timeout 300s

cd test/integration
AIAPI_FORCE_SQLITE=1 go test -count=1 -p 1 -run 'TestAPIKey_List' ./tests/api_key/list/ -v
# 如本机有 MySQL 测试实例，再用 AIAPI_MYSQL_DSN 跑同一组集成用例
```

---

## 10. 实施与验证记录（2026-12-28）

本次按 `.claude/skills/ai-gateway-api-rd-workflow` skill 的 Phase 0~10 分阶段顺序执行（每阶段暂停并经用户确认后进入下一阶段），并完整参考了 `ai-gateway-api-integration-test-design` skill 的 12 项检查清单与 10 条反面模式。全程未执行任何 `git commit` 或 `git push`。

### 10.1 最终交付范围与评审调整记录

1. **`keyword` 参数已按评审结论移除**：不提供跨字段 OR 的 `keyword`，改由列级参数覆盖标识/描述/Key 检索；接口新增 Query 参数最终为 **9 个**——**7 个筛选参数**（`id`、`key`、`key_suffix`、`description`、`quota_plan_unlimited`、`rate_limit_policy_enabled`、`entity_name`）加 **2 个排序参数**（`sort_by`、`sort_order`）。
2. **纳入 `key_suffix` 尾 4 检索（选项 A）**：新增 `api_keys.key_suffix varchar(4) NOT NULL DEFAULT ''` 明文列与普通联合索引 `(product_name, key_suffix)`（非 UNIQUE），配套启动自动幂等回填。响应 JSON 模型 `APIKeyParam` **不含** `key_suffix`，InnerAPI 导出与 BFE 数据面不受影响。
3. **仅修改 `ai-gateway-api` 代码（用户明确要求）**：`ai-gateway-web` 全程未做任何文件改动（`git status` 干净）。因此后端接口已具备全表筛选/排序能力，但当前前端仍开启 `client-filter`，控制台 UI 列内搜索仍只作用于当前页；前端改造方案保留在本文 §6 作为后续迭代参考。
4. **无 `keyword` 后 DAO WHERE 不含 `_or` 组**：所有条件均为参数化等值/`LIKE`/`IN`（`COALESCE` 处理 NULL 外键 `false` 语义），无多 OR 组合爆炸问题。

### 10.2 实际新增与修改文件清单

**后端 Go 代码（修改 11 个文件 + 新增 2 个非测试文件）**：

- 修改：`endpoints/openapi_v1/api_key/list.go`、`main.go`、`model/api_key/api_key.go`（仅 `APIKeyFilter`）、`storage/rdb/api_key/api_key.go`、`storage/rdb/internal/dao/internal/curd.go`、`storage/rdb/internal/dao/table_api_keys.go`、`table_entities.go`、`table_quota_plans.go`、`table_rate_limit_policies.go`（上述 3 个 DAO 文件仅各加 1 个窄预查函数）。
- 新增：`storage/rdb/internal/dao/table_api_keys_where.go`（`TAPIKeyListExtraCond`、`TAPIKeyBuildListWhere`）、`storage/rdb/api_key/suffix_backfill.go`（`keyLast4`、`BackfillAPIKeySuffix`），均含 License 头。
- 签名兼容性：`APIKeyStorager` 接口、`APIKeyManager` 公开方法签名、`TAPIKeyList`/`TAPIKeyCount` 签名全部未变，8 处既有测试 fake 零改动。

**数据库 DDL、升级脚本与文档**：

- 修改 `db_ddl.sql`、`db_ddl_sqlite.sql`（全量建库加列加索引）；新增 `database/db_ddl_upgrade_key_suffix.sql`（MySQL 直接执行段 + SQLite 注释段）；更新 `docs/zh_cn/upgrade.md`。
- 文档更新：`design-docs/api-define/OpenAPI接口定义/api-keys.md` §2.2，`design-docs/sys-design/` 下《接口层设计文档》《模型层设计文档》《存储层设计文档》《数据库设计文档》，以及本目录三份 `modifications` 文档。`AGENTS.md`、`00-common.md`、`summary.md`、InnerAPI `api-define` 与 schema 定义文件均无需改动。

### 10.3 实施期与初稿方案的细节差异（已同步回文档正文）

1. **WHERE 拼装落点**：Go `internal` 包可见性规则使 `storage/rdb/api_key` 不能 import `storage/rdb/internal/dao/internal`，故 map WHERE 的底层拼装放在 `dao` 包新文件 `table_api_keys_where.go` 的 `dao.TAPIKeyBuildListWhere`，storage 的 `buildAPIKeyListWhere(dbCtx, filter, withPage)` 做 filter 转换并委托调用。回填函数放独立 `suffix_backfill.go`。
2. **关联预查 SQL 条数口径**：`FetchAPIKeyList` 与 `CountAPIKeyList` 各自需要完整 WHERE，故每类启用的关联筛选每请求执行 **2 次**窄预查（列表 1 次 + COUNT 1 次），而非初稿估算的 1 次。仍严格常数级且与页大小无关；无筛选预查时仍保持 #337 的最多 6 条 SQL，三类关联筛选全开时最多 `6 + 2×3 = 12` 条 SQL。实测 5 次请求预查增量精确为 10。
3. **Entity 名称字符集约束**：#308 规定 `entities.name` 只允许 `^[a-z0-9_@_-]+$`（小写 ASCII），因此集成测试中 Entity 名使用小写 ASCII，并用 `entity_name` 参数分别测 ASCII 子串命中与非 ASCII 子串 0 命中。
4. **测试基建细节**：
   - `StartServerWithSharedInfra` 传非空 `sharedDBPath` 会跳过建表，重启回填集成用例先显式 `InitTestDB` + `SeedTestData`。
   - `testutil.Client.Get` 不做 URL 转义，测试统一用 `sfEscape`（`url.QueryEscape`）编码含空格/制表符/`%`/中文的查询值。
   - SQLite 单写者测试环境下后台审计刷盘与写事务偶发 0ms `SQLITE_BUSY`（0ms 返回），仅对 fixture 写操作（POST/PATCH/清理 DELETE）做有限退避重试；**列表 GET 断言与 422 断言绝不重试**。测试直连 DB 句柄在 HTTP 写操作前立即关闭。
   - `storage/rdb/api_key/api_key_test.go` 内嵌 `CREATE TABLE api_keys` 补了 `key_suffix` 列以兼容既有单测。
5. **升级脚本文件组织**：单文件 `database/db_ddl_upgrade_key_suffix.sql` 中 MySQL `ALTER TABLE` 直接可执行，SQLite 两句以注释形式给出并在 `upgrade.md` 提供可复制的 SQLite 命令，避免混用客户端报错。

### 10.4 新增与修改的测试清单

**单元测试（全部新增，另修改 1 处既有内嵌 DDL）**：

| 文件 | 测试函数 |
|---|---|
| `endpoints/openapi_v1/api_key/list_filter_test.go` | `TestListAction_ServerFilterParamsPassThrough`、`TestListAction_KeySuffixValidationAndReadonlyMask`、`TestListAction_ServerFilterInvalidParams422`（17 个子用例 + 边界正对照，断言零查询副作用） |
| `storage/rdb/api_key/list_filter_suffix_test.go` | `TestAPIKeyServerFilter_FuzzyExactAndSorting`、`TestAPIKeyServerFilter_KeySuffixEncryptedAndWritePath`、`TestAPIKeyServerFilter_AssociatedFiltersAndNullSemantics`、`TestAPIKeyServerFilter_AssociatedFalseWithEmptyMatchedSet`、`TestBackfillAPIKeySuffix_MixedPlainCipherMultiBatchAndIdempotent`、`TestBackfillAPIKeySuffix_FailFastOnMissingColumnAndCorruptCipher`、`TestKeyLast4EdgeCases` |
| `storage/rdb/internal/dao/table_api_keys_map_test.go` | `TestQueryListMap_ProjectionAndWhere`、`TestTAPIKeyListByMapAndCountByMap_NoConditionLoss` |
| `storage/rdb/api_key/api_key_test.go`（既有文件） | 仅内嵌建表 SQL 加 `key_suffix` 列，原测试逻辑未改 |

**集成测试（`test/integration/tests/api_key/list/server_filter_test.go`）**：

- `TestAPIKeyListServerFilter`：子用例 `AK-2-014`~`AK-2-020`（7 个，共享 `sm` 上各自独立 Entity 隔离并清理）。
- `TestAPIKeyListBackfillRestart`：`AK-2-021`（共享 SQLite 文件重启实例，验证 `main.go` 启动回填端到端）。
- `TestAPIKeyListEncryptedFilterPerf`：`AK-2-022`（带 keyring 独立实例，验证密文落盘与精确/尾号检索 + 预查 SQL 计数锁）。
- OpenAPI / InnerAPI schema 文件未改（响应字段与导出结构均无变化），由全量 schema 测试验证。

### 10.5 验证结果汇总（全部实测执行，未伪造结果）

- **环境说明**：Windows Git Bash 无 `make`（用 Makefile 对应 `go test` 等价命令执行）；`license-eye` 未安装（未联网安装，新增文件均手动使用与包内一致的 License 头）。本机 MySQL 8.4 在 `127.0.0.1:3307` 可用（`AIAPI_MYSQL_DSN='root@tcp(127.0.0.1:3307)/'`）。
- **编译与静态检查**：`go build ./...` 通过，`go vet` 受影响包与集成测试包通过。
- **单元测试**：`./model/... ./lib/... ./endpoints/...`、`./storage/...` 全部通过；全仓 `go test -count=1 -timeout 300s -p 1 ./...` **exit=0、0 FAIL**；`model/` 语句覆盖率 **85.6% ≥ 70%**。
- **Schema 测试**：SQLite `./tests/schema/...` **PASS exit=0**（`schema/report` 按自身约定因未设 `REPORT_MYSQL_DSN` 跳过）；MySQL `./tests/schema/openapi/...` 与 `./tests/schema/innerapi/...` **PASS exit=0**。
- **SQLite 集成回归**：`./tests/api_key/...` + `./tests/innerapi/mod_api_key/...`（11 包全 `ok`）；`./tests/entity/...` + `./tests/innerapi/rate_limit_policy/...` + `./tests/auth/readonly_admin/...` + `./tests/secret_at_rest/...`（14 包全 `ok`）；新增列表用例单独 `-count=5` 连跑全部 PASS（exit=0）。
- **MySQL 集成回归**：`./tests/api_key/...` + `./tests/innerapi/mod_api_key/...`（11 包全 `ok`）；`./tests/entity/delete/`、`./tests/auth/readonly_admin/` 均 `ok`；`-tags mysql` 并发用例 `TestAPIKey_CreateConcurrentMySQL` **PASS**。MySQL `ai_gateway_it_%` 临时库 **0 残留**。
- **升级脚本实测**：在旧 schema（`HEAD:db_ddl.sql` 去掉库级语句）临时库上执行 `database/db_ddl_upgrade_key_suffix.sql` exit=0，`information_schema` 确认列 `varchar(4) NOT NULL DEFAULT ''`、索引 `NON_UNIQUE=1 (product_name,key_suffix)`；临时库已 DROP（过程中一次未过滤 `USE` 的 CLI 测试误建了半成品 scratch 库 `open_bfe`，已核实为本命令创建并 DROP 清理，复核相关临时库均 0 残留）。
- **临时产物清理**：所有调试期临时补丁均已 `git checkout` 还原，临时诊断文件、覆盖率文件、临时 SQL 文件均已删除；根目录 `ai-gateway-api.exe` 为 Phase 7/8/9 重建的最新代码二进制（gitignore 忽略，原本就存在故保留）。

### 10.6 Step 6 沉淀判断与遗留事项

- **不新增 `design-docs/sys-design/details/` 文档**：本次属于列表查询过滤/白名单排序与存储辅助列回填的通用查询范式，设计约束已写入《接口层》《模型层》《存储层》《数据库》四份长期设计文档，无需单独维护细节文档，`summary.md` 索引不变。
- **遗留事项 / 后续待办（非本次代码缺陷）**：
  1. **控制台前端仍需后续接入**：当前 `ai-gateway-web` 仍开启 `client-filter`，界面列内搜索仍为当页过滤。需后续前端版本按本文 §6 去掉 `client-filter`、修复 `pageTable` 的 `on-sort-change` 派发与清空逻辑并接入新参数后，界面才具备全表搜索/筛选/排序。
  2. **存量部署必须先执行 DDL 升级脚本**：`database/db_ddl_upgrade_key_suffix.sql` 需在新二进制启动前执行；漏执行时新进程启动回填会 fail-fast 拒启动并给出脚本路径提示（设计内保护行为）。回填会使被回填老行的 `update_time` 刷新一次（`create_time` 与业务数据不变）。
  3. **检索边界已知约束**：`key` 仅支持完整明文精确匹配（密文列不支持子串），`key_suffix` 仅支持末尾 4 字节精确匹配且可能命中多把同尾候选；`quota_plan_used` 来自 Redis 不在 SQL 排序/筛选范围内（本次也未改前端列按钮）。
  4. **Git 提交**：按 skill 与用户要求未执行任何 `git commit`/`git push`；如需提交需用户另行明确授权，且后端与后续前端改动应分开说明/提交。
