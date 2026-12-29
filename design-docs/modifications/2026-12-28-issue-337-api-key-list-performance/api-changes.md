# 接口变更说明：#337 API Key 列表性能优化

## 1. 结论

- **无接口新增/删除，无 URI、HTTP Method、权限点变化**（仍为 `GET /open-api/v1/api-keys`，`FeatureAPIKey + ActionReadAll`）。
- **无 Query 参数变化**：`page`（默认 1，必须 >0，非法 422）、`page_size`（默认 20，范围 1-100，非法 422）、`enabled`、`entity_id`（≤64 字符）、`unlimited_quota` 及错误码行为均保持 #303 之后的现状。
- **响应主结构不变**：`Data` 仍为 `{ list: [...], pagination: { page, page_size, total } }`；`list` 元素中的 `id`、`key`（含只读掩码规则）、`description`、`enabled`、`quota_plan`（含 `balance`）、`rate_limit_policy`、`route_rules`、`entity` 等字段完整保留。
- **`total` 口径不变**：仍为「满足 `enabled` / `entity_id` / `unlimited_quota` / `product_name` 过滤条件、与分页无关的总条数」，只是计算方式从不带分页的全量 `FetchAPIKeyList` 改为 `SELECT count(*)`。
- **唯一的响应 JSON 差异**：未写入接口文档、前端也未使用的顶层冗余字段 `remaining_quota` 不再返回（原由 `newResponse` 调 `GetRemainingQuota` 写入；`quota_plan.balance.remaining` 继续正常返回）。另有 Redis 异常时的错误表现优化（由 500 变为正常返回主数据），详见 §3。

## 2. 受影响接口与行为对照

### `GET /open-api/v1/api-keys`

| 场景 | 变更前（当前 HEAD） | 变更后 |
|---|---|---|
| `GET /api-keys`（无分页参数） | 200，`list` 为前 20 条，`page=1, page_size=20, total=匹配总数`；但内部对全量 N 条跑完整 `FetchAPIKeyList` | 状态码、`list` 分页内容、`pagination` 数值口径**完全相同**；内部只做 1 次分页查询 + ≤4 次关联 `IN` + 1 次 `COUNT(*)` |
| `GET /api-keys?page=2&page_size=1` | 第 2 条，`total`=过滤后总数；页内每条 key 单查 4 类关联 + 单查 Redis，再全量拉 N 条算 total | 返回数据相同；只查当前 1 条及关联 `IN` 批量数据 + `COUNT(*)` |
| `enabled=false` / `entity_id=...` / `unlimited_quota=...` 过滤 | `list` 按过滤分页，`total` 为过滤后总数（#303 修复后） | **完全一致**（`COUNT(*)` 复用同一个 `newAPIKeyFilterToParam` 转换过滤条件） |
| `page=0/-1`、`page_size=0/101` | 422（`ValidatePagination` 文案不变） | **不变** |
| `entity_id` 长度 > 64 | 422 `entity_id must be <= 64 characters...` | **不变** |
| 关联 ID 对应记录已不存在 | 不报错，`quota_plan`/`rate_limit_policy`/`route_rules` 回退为空默认对象（`route_rules.enabled=false`、`rules=[]`），`entity` 省略 | **不变**（批量 map 未命中时保留同样的默认值初始化） |
| `quota_plan.balance` | 非无限配额且有 `quota` 时由 `populateQuotaBalances` 批量填充 `used`/`remaining`；`QuotaPlan.Unlimited=true` 时填 sentinel（`used=0, remaining=100000000`） | **不变**（仍走同一 `populateQuotaBalances`） |
| `key` 字段可见性 | 系统管理员明文；系统只读管理员 `xmask.Secret` 掩码 | **不变**（`newResponse` 保留 `IsSystemReadonly()` 与 `xmask.Secret`） |
| 顶层 `remaining_quota` | 有限配额 key 出现该字段（`GetRemainingQuota` 结果，≥0）；key 级 `unlimited_quota=true` 或 `quota_plan.unlimited=true` 时因 `omitempty` 省略 | **不再返回**（`RemainingQuota` 保持 nil，被 `omitempty` 省略） |
| Redis 读取异常 | model 层 `BatchGetRemaining` 失败仅 Warn 降级；但随后 `newResponse` 的 `GetRemainingQuota` 单 key GET 若失败会返回 error → **接口整体 500** | 不再有 `GetRemainingQuota` 单查；Redis 余额读取失败统一走 model 层 Warn 降级，**主数据仍正常返回 200**（`balance` 可能不填充，与 model 层注释「失败不影响主数据返回」的设计意图一致） |
| 接口耗时 / DB 压力 | 随账号总 AK 数 `N` 线性增长（最多 `2 + 4(N+P)` 条 SQL、`N+P` 行解密、全量 MGET + 页内单 key GET） | 与 `N` 无关的常数级查询（最多 6 条 SQL，`P` 行解密，按 `unit` 分组的 MGET） |

### 其他接口

| 接口 | 变化 |
|---|---|
| `GET /open-api/v1/api-keys/{id}` | 路径、鉴权、返回结构不变；同样不再经 `newResponse` 返回顶层 `remaining_quota`（`quota_plan.balance` 已由 `FetchAPIKey` → `populateQuotaBalance` 填充，不受影响）；只读掩码不变 |
| `DELETE /open-api/v1/entities/{id}`（挂载检查内部调用） | 对外行为不变：有挂载 API Key 仍 409 `cannot delete entity with associated api-keys`，无挂载正常删除；仅内部由「全量拉 AK 并展开关联」改为 `COUNT(*)` |
| 其他内部 `FetchAPIKeyList` 调用方（导出、配额同步等） | `APIKeyManager.FetchAPIKeyList` 与 `APIKeyStorager.FetchAPIKeyList` 签名保持不变；`FetchAPIKeyList` 内部关联填充改批量后，这些直接调用 manager 列表方法的地方（如 entity 删除检查改走 count 后仅剩外部 HTTP 列表）同样受益，返回数据内容不变 |

## 3. 关于 `remaining_quota` 字段的说明与兼容性评估

### 3.1 事实依据

1. **不在接口契约中**：`design-docs/api-define/OpenAPI接口定义/api-keys.md` §1 数据模型字段表、JSON 示例和 §2.2 列表返回说明均未列出 `remaining_quota`；文档明确指定的余额位置是 `quota_plan.balance.used` 与 `quota_plan.balance.remaining`（`:23-26`、`:300`、`:324`）。
2. **前端不消费**：在当前 `ai-gateway-web` 全量 `src/` 中 grep `remaining_quota` **0 处匹配**。`ApiKeyList.vue` 展示配额用量用的是 `quota_plan.balance.used`（`:273,565`），详情抽屉 `ApiKeyView.vue` 也是用 `quota_plan.balance.used` 与 `quota` 计算（`:410-416`）。
3. **本身是历史冗余**：`remaining_quota` 只出现在 `APIKeyParam.RemainingQuota`（`*float64`，`model/api_key/api_key.go:62`）以及 `newResponse` 的赋值里；`quota_plan.balance.remaining` 与其数值来源相同（同一个 Redis key 经 `PtrFromRedisValue` 换算并钳 0，单位包括 `total_token` 和 `RMB`）。

### 3.2 处理决策与备选

- **主方案（采纳）**：从 `newResponse` 中彻底移除 `GetRemainingQuota` 调用，`RemainingQuota` 不再赋值（`omitempty` 自动省略该 key）。`APIKeyParam.RemainingQuota` 字段与 `GetRemainingQuota` 函数在 Go 代码中保留（不删导出符号），仅 HTTP 列表/详情响应不再填充。
- **备选（若评审仍担心未知外部脚本读取了该未文档化字段）**：不调用 Redis，在 `newResponse` 中直接从已批量填好的 `one.QuotaPlan.Balance.Remaining` 赋值给 `RemainingQuota`（仅当非 nil 且需要保持原有限配额语义时赋值，零额外 SQL/Redis I/O）。这样能完全做到「响应 JSON 一个字段都不少」，同时仍消除全部 Redis N+1。实施时若选此项，仅需同步删除本节「不再返回」的表述并在 `api-keys.md` 保持文档不变即可。

### 3.3 对调用方的建议

- 已有调用方读取余额统一使用文档化的 `quota_plan.balance.remaining`（以及 `used`、`quota`、`unit`），不要使用未文档化的顶层 `remaining_quota`。
- 分页调用方无需调整；无参调用方继续得到 `page=1, page_size=20`（#303 既定行为），依赖「无参拿全量」的脚本应显式翻页。

## 4. 文档同步点（实施时）

| 文件 | 改动 |
|---|---|
| `design-docs/api-define/OpenAPI接口定义/api-keys.md` §2.2 | 请求参数、`pagination`、过滤条件、错误码均无需改动；`list` 说明可补一句「`quota_plan.balance` 为实时批量读取的配额余额」；因 `remaining_quota` 原本未写入文档，删除响应输出无需修改字段表 |
| `design-docs/api-define/OpenAPI接口定义/00-common.md` | 无需修改（分页默认值/422/过滤 `total` 定义均不变） |
| 本目录 `change-summary.md` / `design-changes.md` | 已给出完整方案、风险与测试验收标准 |

## 5. 验收对照（对应 Issue #337 建议修复逐条核对）

| Issue 建议 | 本方案落实情况 |
|---|---|
| `populateAssociatedData` 改批量查询（按 ID 集合 IN 查 quota_plan / rate_limit_policy / route_rules / entity），或列表不展开关联对象 | **采纳批量 `IN` 展开**：新增 `populateAssociatedDataBatch` 与 4 个 adapter/storager 的 `Fetch*ByIDs` 批量方法，走主键/`uk_entity_id` 索引，ID 去重、空集跳过、分块 500；保留完整关联字段与默认值，前端零改动 |
| 去掉 `newResponse` 里对 `GetRemainingQuota` 的重复调用（`FetchAPIKeyList` 已批量填充） | **采纳**：`newResponse` 删除 `GetRemainingQuota` 与 `RemainingQuota` 赋值，只保留只读角色掩码；余额完全由 model 层 `populateQuotaBalances` 批量 MGET 提供 |
| `total` 用单独的 `COUNT(*)` 查询，不要第二次全量 `FetchAPIKeyList` | **采纳**：新增 `APIKeyManager.CountAPIKeyList` → `APIKeyStorager.CountAPIKeyList` → `dao.TAPIKeyCount`（`SELECT count(*)`，显式剥离 `Limit`/`OrderBy`，复用同一过滤条件转换） |
| 前端 `ApiKeyList` 默认带 `page/page_size` | **已核实当前前端已满足**：当前 `ai-gateway-web`（含 `7dc6927`）`ApiKeyList.vue:549` 已显式传 `page`/`page_size` 且开启 `server-pagination`；后端自 #303 起也对无参请求强制默认 20 条分页。无需本 issue 修改 `ai-gateway-web` |

## 6. 参数默认值、校验规则与示例（供 Phase 2 对照）

### 6.1 Query 参数默认值与校验规则（本次无变更）

| 参数 | 类型 | 必填 | 默认值 | 合法性条件与错误 |
|---|---|---|---|---|
| `page` | int | N | 1 | 若传入必须 >0，否则 422（`page must be > 0, got ...`） |
| `page_size` | int | N | 20 | 若传入必须在 1~100，否则 422（`page_size must be between 1 and 100, got ...`） |
| `enabled` | bool | N | 不过滤 | 布尔字符串（`true`/`false`） |
| `entity_id` | string | N | 不过滤 | 长度 ≤64 字符，否则 422（`entity_id must be <= 64 characters...`） |
| `unlimited_quota` | bool | N | 不过滤 | 布尔字符串 |

InnerAPI：无字段、参数或导出格式变更。

### 6.2 请求与响应示例

请求示例：

```http
GET /open-api/v1/api-keys?page=1&page_size=20&enabled=true
```

200 成功响应示例（`Data` 内容）：

```json
{
  "list": [
    {
      "id": "apikey-001",
      "key": "ak-2v8x9k3m7p",
      "description": "BFE项目测试Key",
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

> 注：外层实际响应由 `xreq` 包装为 `{ "ErrNum": 200, "ErrMsg": "success", "Data": ... }`；示例中未关联策略时 `rate_limit_policy.rules` 的序列化形态以 `rate_limit_policy` 现有单查/列表实际转换结果为准（既有 `api_key.RateLimitPolicyParam{}` 占位与 adapter 转换行为保持不变，实施与集成断言按合同中的非空结构核对，不为凑示例改动默认值逻辑）。
