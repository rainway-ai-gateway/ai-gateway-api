# 接口变更说明：`/entities` 列表性能优化（COUNT(*) 与批量预加载）

## 1. 结论

- **对外 API 契约零破坏性变更，无新增/修改/删除 Query 参数或 Body 字段**：
  - `GET /open-api/v1/entities` 的 URI、HTTP Method、权限点（`iauth.FA(iauth.FeatureEntity, iauth.ActionReadAll)`）、分页默认值与规则、过滤参数名称与类型、响应 JSON 字段全部保持不变。
  - 这是**纯后端内部查询效率与内部检查方式优化**：外部调用方看到的响应内容、分页元数据、`total` 口径与错误返回均不变，只是服务端查询 SQL 与 Redis 访问次数从 O(N) 降为常数级。
- **没有 #341 那种前端搜索模式问题**：前端 `EntityList.vue` 无参拉全量后在本地分页/搜索/排序，本次**不修改前端代码**，也不改变 `/entities` 无参返回全量的行为。
- **无 InnerAPI 导出格式/字段变更，无数据库表结构或索引变更，无需增量升级 SQL**：`entities` 表所需索引（`uk_entity_id`、`uk_name`、`idx_parent_id`、`idx_type`、`idx_quota_plan_id`、`idx_route_rules_id`）均已存在。

## 2. `GET /open-api/v1/entities` 参数与行为不变项清单

目标接口为 **`GET /open-api/v1/entities`**。其现有契约（`design-docs/api-define/OpenAPI接口定义/entities.md` §2.2）保持不变：

| 参数/规则 | 当前行为（本次保持不变） | 实现位置/依据 |
|---|---|---|
| `page`（int） | 未传分页参数时返回全量；显式分页时 `page<=0` 按 1 处理（clamp，**非 422**） | `xreq.OptionalPagination` + `ResolvePagination`（`lib/xreq/pagination.go:82`） |
| `page_size`（int） | 未传分页参数时返回全量且 `pagination.page_size=total`（空集合为 0）；显式分页时默认 20，`<1` 按 20，`>100` 按 100（clamp，**非 422**） | 同上；`EntityListAction` 无参分支逻辑 |
| `id`（string） | 按 Entity ID 过滤（`entity_id` 列映射） | `EntityFilter.EntityID` `form:"id"` |
| `name`（string） | **按名称精确过滤**（`name = ?`），不是模糊 LIKE | `entityFilterToParam` 将 `Name` 映射到 `TEntityParam.Name`（`db:"name"`）；`entity/create.go` 重名检查依赖此精确语义，故严禁改模糊 |
| `type`（string） | 按 Entity 类型名过滤；空串 `""` 视为不过滤（`list.go` 归一） | `list.go` 空串置 nil |
| `parent_id`（string） | 按父 Entity ID 过滤；空串视为不过滤 | 同上 |
| `quota_plan_id`（int64） | 按配额计划 ID 过滤 | `EntityFilter` form tag |
| `route_rules_id`（int64） | 按路由规则 ID 过滤 | `EntityFilter` form tag |
| `pagination` 响应 | `page`、`page_size`、`total`（int）；`total` 为**满足过滤条件的总条数，与分页无关**；空集合 `list` 为 `[]` 而非 `null` | `EntityListResponse` 结构不变 |

### 列表元素 `quota_plan.balance` 文档修正（代码行为不变，仅修文档滞后）

- 现状代码 `EntityManager.FetchEntityList` 末尾调用 `populateQuotaBalances` 批量从 Redis 填充 `quota_plan.balance`（含无限配额 sentinel `used=0, remaining=100000000`），前端 `EntityList.vue` 也已经在读取 `quota_plan.balance.used`。
- `entities.md` §2.2 字段表却写着 `quota_plan`「不含balance字段」，属于过时描述。本次 Phase 2 将该描述修正为与实际行为一致（与 #337 后 `/api-keys` 的 `balance` 说明口径一致）。
- **代码返回 JSON 不增删任何字段**：`balance` 在本次修复前后都照常返回。

## 3. 行为对照表（修复前 vs 修复后）

### `GET /open-api/v1/entities`

| 场景 | 修复前（当前 HEAD `49979dc`） | 修复后 |
|---|---|---|
| `GET /entities`（无分页参数，前端默认模式） | 200，`list` 返回全部匹配 Entity（`page=1, page_size=total, total=N`），内部逐行单查最多 3N 条关联 SQL + 批量 MGET | 状态码、返回行数、`pagination` 数值、元素字段与关联对象**完全不变**；内部改为最多 3 条关联 `IN` 批量查询 + 同样的按 `unit` 分组 MGET；默认顺序显式 `id ASC` |
| `GET /entities?page=1&page_size=20` | 200，`list` 为当前页，`total`=匹配总数；但内部对页内做关联单查后，又**全量拉 N 行并做全部关联单查 + 全量 Redis 余额读取**只为 `len` | 返回结构、`list` 分页内容、`pagination` 数值**完全不变**；内部仅 1 条分页 SELECT + ≤3 条关联 `IN` + 1 条 `COUNT(*)`，count 不查关联不读 Redis |
| `GET /entities?page=&page_size=`（显式空串参数） | **原存在缺陷**：返回 `total=0` 空页（`BindForm` 绑定 0 指针未清空拼成 `LIMIT 0,0`），违反合同「按未传处理」 | **按合同修复**（`else` 清空指针）：与未传参数等价返回全量 `page=1, page_size=total, total=N`（skill 合同唯一依据，不固化缺陷） |
| `enabled` 不适用；按 `type`/`parent_id`/`name`/`id`/`quota_plan_id`/`route_rules_id` 过滤后分页 | `total` 为过滤后总数（#303 已修复过滤条件复用），列表字段完整 | `total` 仍严格等于同一过滤条件的总数（`CountEntityList` 与列表共用 `entityFilterToParam` 转换） |
| 过滤后无匹配记录（如 `name=不存在`） | `list=[]`（非 null），`pagination` 正常 | **完全一致** |
| `page=0/-1`、`page_size=0/101` 等非法值 | 按 `ResolvePagination` clamp（`page→1`，`page_size` 0→20，101→100），返回 200 | **完全不变**（`EntityListAction` 分页参数处理一行不改） |
| `name` 精确查询（`?name=op`） | 只返回 `name == "op"` 的行（子串如 `?name=o` 不命中 `op`） | **完全不变**（精确 `name = ?`） |
| 空字符串过滤参数（`type=""`、`parent_id=""`） | 视为不过滤 | 不变 |

### 其他受内部实现影响的接口（对外行为全部不变）

| 接口 / 内部调用方 | 对外/导出行为 | 内部变化 |
|---|---|---|
| `DELETE /open-api/v1/entities/{id}`（`entity/delete.go`） | 有子 Entity 仍返回 **409** `entity has children, cannot delete`；有挂载 API Key 仍返回 409；无子节点且无挂载正常删除；`APIKeyManager.CountAPIKeyList` 检查保持不变 | 子节点检查从「全量拉子 Entity 展开关联 + 读余额再 `len>0`」改为 1 条 `CountEntityList`（`COUNT(*)`） |
| `DELETE /open-api/v1/entity-types/{type_name}`（`entity_type/delete.go`） | 类型下有关联 Entity 仍返回 **409** `cannot delete entity type with associated entities`；无引用正常删除 | 引用检查改为 1 条 `CountEntityList` |
| `POST /open-api/v1/entities`（`entity/create.go`） | 同 `type` 下同名 Entity 已存在仍返回原有重复错误（`xerror.WrapDuplicateData("entity")`，与现有一致）；创建流程其余步骤不变 | 同名检查从 `FetchEntityList` 全量展开改为 1 条 `CountEntityList`（精确 `Type` + `Name` 条件不变） |
| InnerAPI 导出（`/configs/mod-ai-route` 等通过 `imods` 调 `FetchEntityList`）及配额余额同步、`entity_type` 内部检查等直接调用 `FetchEntityList` 的内部方 | 导出配置格式、内容、字段语义**不变**（列表元素序列化结果一致，详见 `design-changes.md` 的逐字段等价约束与测试） | 关联填充改批量 `IN`，SQL 从 `3N` 降为 ≤3 条 `IN`，内部查询更快 |
| `GET /open-api/v1/entities/{id}`（详情） | 完全不变 | 继续走原 `populateAssociatedData` 单查路径（本次不改） |
| `GET /entity-types` | 正常无参全量与显式分页行为完全不变；**顺带修复一个既有合同缺陷**：此前传空串 `?page=&page_size=` 会错误返回 `total=0` 空列表，现按 `entity-types.md` 合同修复为与未传等价的全量返回 | Phase 7 测试发现 `entity_type/list.go` 与 `entity/list.go` 同样漏清 `BindForm` 空串绑定的 `0` 指针（拼成 `LIMIT 0,0`），按 skill 同族接口对齐原则在两处 `!paginated` 分支补 `filter.Page = nil; filter.PageSize = nil`（其余 `/entity-types` 查询逻辑含二次全量 `total` 均不改） |

## 4. 参数默认值、校验规则与示例（实施 Phase 2 核对用）

### 4.1 Query 参数默认值与校验规则（本次无变更）

| 参数 | 类型 | 必填 | 默认值 / 无参行为 | 合法性条件与处理 |
|---|---|---|---|---|
| `page` | int | N | 未传分页参数返回全量；显式传分页时默认 1 | `<=0` clamp 为 1（不返回 422） |
| `page_size` | int | N | 未传分页参数时为 `total`（空集 0）；显式分页时默认 20 | `<1` clamp 为 20，`>100` clamp 为 100（不返回 422） |
| `id` / `name` / `type` / `parent_id` | string | N | 不过滤 | 精确匹配（`type`/`parent_id` 空串忽略） |
| `quota_plan_id` / `route_rules_id` | int64 | N | 不过滤 | 整数解析（非法非整数字符串按 `BindForm` 既有行为返回参数错误） |

InnerAPI：无参数、字段或导出格式变更。

### 4.2 请求与响应示例

请求示例（显式分页）：

```http
GET /open-api/v1/entities?page=1&page_size=20&type=dep
```

200 成功响应示例（`Data` 内容，外层由 `xreq` 包装为 `{ "ErrNum": 200, "ErrMsg": "success", "Data": ... }`）：

```json
{
  "list": [
    {
      "id": "entity-1001",
      "name": "op-team",
      "description": "运营团队",
      "type": "dep",
      "parent_id": null,
      "allow_models": ["*"],
      "block_models": [],
      "create_time": 1716883200,
      "update_time": 1716883200,
      "quota_plan": {
        "unlimited": false,
        "pass_when_no_enough_quota": false,
        "quota": 1000000,
        "unit": "total_token",
        "reset_period": "monthly",
        "balance": { "used": 200000, "remaining": 800000 }
      },
      "rate_limit_policy": { "enabled": false, "rules": null },
      "route_rules": { "enabled": false, "rules": [] }
    }
  ],
  "pagination": { "page": 1, "page_size": 20, "total": 1 }
}
```

> 注：示例中 `quota_plan`/`rate_limit_policy`/`route_rules` 的默认字段形态以既有单查/批量转换的实际序列化行为为准（批量路径与单查路径由单测逐字节 JSON 相等断言锁定，不以示例凑改默认值逻辑）；无关联/关联缺失时的字段省略由 `omitempty` 与 §2.2 单查原语义共同决定。`pagination.total` 为过滤后总条数而非 `list` 长度。

## 5. 文档同步点（Phase 2 / Phase 3 执行）

| 文件 | 改动 |
|---|---|
| `design-docs/api-define/OpenAPI接口定义/entities.md` | **已在 Phase 2 完成文档对齐**（代码行为不变）：除 §2.2 列表外，核查还发现 §2.1 创建、§2.3 详情、§2.4 PUT、§2.5 PATCH 共 5 处返回说明误写「不含/不返回 balance」（实际代码均走 `FetchEntity` 返回 `balance` 且现有集成测试已断言存在），已全部统一更正为包含实时 `balance` 并补齐 JSON 示例中的 `balance`；§2.2 参数表与分页 clamp/无参全量规则保持不变，补了过滤与 `total` 口径说明 |
| InnerAPI 接口定义 | 无需修改（导出字段与映射无变更） |
| `00-common.md` | 已将 `## 8. 配额计划（QuotaPlan，不含 balance）` 标题改为 `## 8. 配额计划（QuotaPlan）`（正文原本就定义 `balance` 为只读返回字段，输入侧「无需传入 balance」说明保留不变） |

## 6. 验收对照

| 核查点 | 本方案落实 |
|---|---|
| 分页 `total` 用 `COUNT(*)`，不再全量拉列表取 `len` | 新增 `CountEntityList` → `TEntityCount`，`list.go` 显式分页 `total` 改调它；`entity/delete`、`entity_type/delete`、`entity/create` 的存在性检查同样改 count |
| 消除逐行单查关联 N+1 | 复用 #337 已就绪的 `FetchQuotaPlansByIDs`/`FetchRateLimitPoliciesByIDs`/`FetchRouteRulesByIDs` 批量方法做 3 类关联 `IN` 预加载（500 分块、空集跳过），关联对象内容不变，只有当前页（或无参全量集）做一次批量余额 MGET |
| 无参全量返回契约与前端现有搜索行为不被破坏 | 明确不改无参 `OptionalPagination` 分支、不改 `page_size=total`、不改任何 Query 参数、不改前端；`name` 保持精确等值 |
| 响应字段与默认值形态不变 | 保留 `quota_plan.balance` 批量填充；按 `entity` 特有的 nil/默认规则逐字段回填（`QuotaPlan` 值拷贝隔离指针）；`FetchEntity` 详情单查路径不动；新增单测逐字节 JSON 对比单查与批量输出 |
| 表结构、索引、导出格式、数据面不受影响 | 无 DDL、无新增索引；导出字段映射零改动，批量预加载结果经导出回归验证一致 |
