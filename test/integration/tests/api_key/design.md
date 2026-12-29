# API-Key 测试用例设计文档

## 1. 模块概述

API-Key 模块负责 API-Key 的管理，包括创建、查询、更新、删除 API-Key；管理 API-Key 的配额计划（QuotaPlan）、限流策略（RateLimitPolicy）、路由规则（RouteRules）及 Entity 挂载关系。v0.3.0 起支持导入外部 `key`，且列表/详情接口的 `quota_plan` 包含实时 `balance`；`PUT/PATCH` 更新时 `key` 字段忽略。配额计划 `unit` 支持 `total_token` 与 `RMB`，金额型配额使用 `DECIMAL(18,8)` 存储，余额从 Redis 实时读取，精度为 1e8。列表查询在服务端采用关联对象批量预加载与 `COUNT(*)` 计算 `pagination.total`（issue #337），返回完整 `quota_plan`（含 `balance`）/`rate_limit_policy`/`route_rules`/`entity`；列表与详情均不返回顶层 `remaining_quota` 字段，剩余额度统一读取 `quota_plan.balance.remaining`。

自 issue #341 起，`GET /open-api/v1/api-keys` 支持**服务端全表筛选与排序**（契约以 `design-docs/api-define/OpenAPI接口定义/api-keys.md` §2.2 为准）：新增 `id`（标识子串模糊）、`key`（完整 Key 精确哈希）、`key_suffix`（末尾 4 字节精确，明文存储辅助列）、`description`（描述子串模糊）、`quota_plan_unlimited`（关联计划 `unlimited`）、`rate_limit_policy_enabled`（关联策略 `enabled`）、`entity_name`（挂载 Entity 名称模糊）、`sort_by`（白名单 `id`/`description`/`enabled`/`create_time`）、`sort_order`（`asc`/`desc`）共 9 个可选参数。非空条件取 AND（`key` 与 `key_suffix` 非空互斥 422），`total` 与 `list` 共用同一过滤条件构造。`key_suffix` 为数据库检索辅助列，**不在响应 JSON 字段中返回**；服务端启动时会自动补齐存量行的 `key_suffix`。按交付约定本次仅修改 `ai-gateway-api` 后端代码（`ai-gateway-web` 前端 `client-filter` 改造不在本次范围），集成测试直接通过 HTTP 请求验证后端接口全表行为。

## 2. 接口列表

| 编号 | 接口名称 | 方法 | 路径 | 说明 |
|------|----------|------|------|------|
| AK-1 | 创建 API-Key | POST | `/open-api/v1/api-keys` | 支持传入外部 key |
| AK-2 | 查询 API-Key 列表 | GET | `/open-api/v1/api-keys` | 分页列表，支持全表筛选/排序，quota_plan 含 balance |
| AK-3 | 查询单个 API-Key | GET | `/open-api/v1/api-keys/{id}` | 详情，quota_plan 含 balance |
| AK-4 | 全量更新 API-Key | PUT | `/open-api/v1/api-keys/{id}` | 全量替换，key 字段忽略 |
| AK-5 | 部分更新 API-Key | PATCH | `/open-api/v1/api-keys/{id}` | 部分更新，key 字段忽略 |
| AK-6 | 删除 API-Key | DELETE | `/open-api/v1/api-keys/{id}` | 级联删除专属资源 |
| AK-7 | 查询配额计划 | GET | `/open-api/v1/api-keys/{id}/quota-plan` | 返回完整 quota_plan 含 balance |
| AK-8 | 重置配额余额 | POST | `/open-api/v1/api-keys/{id}/quota-plan/reset` | 重置余额，可指定新 quota |
| AK-9 | 更新配额计划（余额差异化调整） | PUT/PATCH | `/open-api/v1/api-keys/{id}` | 变更 quota_plan 时调整 Redis 余额：quota 变化保留 used，unit/unlimited 变化重置 |

## 3. 测试用例统计

| 接口 | 测试用例数 |
|------|-----------|
| 创建 API-Key | 11 |
| 查询 API-Key 列表 | 22 |
| 查询单个 API-Key | 2 |
| 全量更新 API-Key | 5 |
| 部分更新 API-Key | 5 |
| 删除 API-Key | 2 |
| 查询配额计划 | 4 |
| 重置配额余额 | 3 |
| 更新配额计划（余额差异化调整） | 6 |
| batch_limits 专项（AK-BL） | 5 |
| **合计** | **65** |

## 4. 认证方式

测试环境配置 `SkipTokenValidate=true`，所有请求无需携带认证头。

## 5. 目录结构

```
api_key/
├── design.md
├── create/
│   └── create_test.go
├── list/
│   ├── list_test.go
│   ├── perf_count_test.go                 # #337 SQL/Redis 计数性能锁（AK-2-012/013）
│   └── server_filter_test.go              # #341 服务端筛选/排序与启动回填（AK-2-014~022）
├── detail/
│   └── detail_test.go
├── full_update/
│   └── full_update_test.go
├── partial_update/
│   └── partial_update_test.go
├── delete/
│   └── delete_test.go
├── quota_query/
│   └── quota_query_test.go
├── quota_reset/
│   └── quota_reset_test.go
├── quota_update/
│   └── quota_update_test.go
└── batch_limits/
    └── batch_limits_test.go     # rate_limit_policy.rules.batch_limits 四维度 + Inner 导出（AK-BL）
```

## 6. 创建 API-Key

### 6.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | API-Key |
| 接口名称 | 创建 API-Key |
| 方法 | POST |
| 路径 | `/open-api/v1/api-keys` |
| 说明 | 创建新 API-Key，支持传入外部 key |

### 6.2 接口参数说明

#### 6.2.1 请求参数

##### Body 参数

| 参数名 | 类型 | 必填 | 说明 | 合法性条件 |
|--------|------|------|------|------------|
| key | string | N | API-Key 值，传入则使用该值 | 长度 1-128；仅允许字母、数字、`-`、`_`；全局唯一 |
| description | string | Y | API-Key 描述 | 必填；长度 <512 |
| expired_time | int64 | N | 过期时间，-1 表示永不过期 | -1 或 Unix 时间戳 ≥ 当前时间 |
| enabled | bool | N | 默认 true | - |
| unlimited_quota | bool | N | 默认 false | - |
| models | []string | N | 默认 ["*"] | 每个元素为 AIModel |
| subnet | []string | N | 默认 ["*"] | 每个元素为 CIDR 或 `"*"` |
| quota_plan | object | N | 配额计划 | `quota` ≥0；`unit` ∈ {`total_token`, `RMB`}；`reset_period` ∈ {never, weekly, monthly} |
| rate_limit_policy | object | N | 限流策略 | enabled=true 时 rules 必填且至少配置 tpm/rpm/max_concurrency(≥0) 之一 |
| route_rules | object | N | 路由规则 | 同公共 RouteRules 类型 |
| entity_id | string | N | 挂载的 Entity ID | 若非空，Entity 必须存在 |

#### 6.2.2 返回数据字段

| 参数名 | 类型 | 说明 |
|--------|------|------|
| id | string | API-Key 唯一标识 |
| key | string | API-Key 值 |
| description | string | 描述 |
| enabled | bool | 是否启用 |
| create_time | int64 | 创建时间 |
| update_time | int64 | 更新时间 |
| expired_time | int64 | 过期时间 |
| unlimited_quota | bool | 是否无限配额 |
| models | []string | 允许访问的模型白名单 |
| subnet | []string | 允许的客户端子网 |
| quota_plan | object | 配额计划（不含 balance） |
| rate_limit_policy | object | 限流策略 |
| route_rules | object | 路由规则 |
| entity_id | string | 挂载的 Entity ID |
| entity | object | 挂载的 Entity 摘要 |

### 6.3 测试场景总览

| 编号 | 场景 | 测试类型 | 简要说明 |
|------|------|---------|---------|
| AK-1-001 | 最小参数创建 | 正常参数 | 验证默认值 |
| AK-1-002 | 完整参数创建 | 正常参数 | 验证嵌套结构 |
| AK-1-003 | 导入外部 key | 正常参数 | v0.3.0 新增能力 |
| AK-1-004 | 导入重复 key | 异常参数 | v0.3.0 全局唯一校验 |
| AK-1-005 | 缺少 description | 必填校验 | 验证 ErrNum=422 |
| AK-1-006 | 非法 key 字符 | 合法性条件 | 验证 ErrNum=422 |
| AK-1-007 | 非法 subnet | 合法性条件 | 验证 ErrNum=422 |
| AK-1-008 | quota_plan 非法 unit | 合法性条件 | 验证 ErrNum=422 |
| AK-1-009 | rate_limit_policy 非法 window_minutes | 合法性条件 | 验证 ErrNum=422 |
| AK-1-010 | route_rules 规则名称重复 | 合法性条件 | 验证 ErrNum=422 |
| AK-1-011 | 创建 API-Key 并指定 RMB 配额 | 正常参数 | `quota=1234.5678`，回读余额一致 |
| AK-1-013 | RMB 配额两位小数 | 边界值 | `quota=0.14`（issue #293 回归锚点，修复前必失败） |
| AK-1-014 | RMB 配额四位小数 | 边界值 | `quota=600.1234`（issue #293 回归锚点，修复前必失败） |
| AK-1-015 | RMB 配额八位小数 | 边界值 | `quota=1000.12345678` |
| AK-1-016 | RMB 配额九位小数 | 合法性条件 | 验证 ErrNum=422，文案指向小数位 |
| AK-1-017 | RMB 配额八位小数且超 9000 万元上限 | 合法性条件 | 验证 ErrNum=422，文案指向上限 |
| AK-1-012 | MySQL 后端 700 并发创建（自动 id） | 并发语义 | 50 goroutine × 14 全部 2xx、id 全局唯一、无 422 Duplicate/500/锁等待（fixes #80/#99；需 `AIAPI_MYSQL_DSN`，`-tags mysql`） |

### 6.4 测试场景详细设计

#### 6.4.1 AK-1-001：最小参数创建（正常参数）

##### 设计思路

验证仅传 `description` 时，默认值正确填充。

##### 前提数据准备

无

##### 执行步骤

1. 发送 POST 请求到 `/open-api/v1/api-keys`。
2. 验证返回结构和默认值。

##### 请求参数

```json
{
    "description": "test-key-min"
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| id | 非空字符串 | NotEmpty |
| key | 非空字符串 | NotEmpty |
| description | "test-key-min" | Equals |
| enabled | true | Equals |
| models | ["*"] | Equals |
| subnet | ["*"] | Equals |
| quota_plan | 非空对象 | IsObject |
| quota_plan.balance | 不存在 | NotExists |

---

#### 6.4.2 AK-1-002：完整参数创建（正常参数）

##### 设计思路

验证传入完整嵌套结构时，返回结构与输入一致，且 `entity` 摘要非空。

##### 前提数据准备

已创建有效 Entity 供挂载。

##### 执行步骤

1. 发送 POST 请求，传入完整参数。
2. 验证返回结构、字段及 `entity` 摘要。

##### 请求参数

```json
{
    "description": "test-key-full",
    "expired_time": -1,
    "enabled": true,
    "unlimited_quota": false,
    "models": ["gpt-4"],
    "subnet": ["10.0.0.0/8"],
    "quota_plan": {
        "unlimited": false,
        "quota": 1000000,
        "unit": "total_token",
        "reset_period": "monthly"
    },
    "rate_limit_policy": {
        "enabled": true,
        "rules": {
            "tpm": [
                {
                    "name": "1m",
                    "model": "*",
                    "window_minutes": 1,
                    "max_tokens": 10000,
                    "step_minutes": 1
                }
            ],
            "max_concurrency": 50
        }
    },
    "entity_id": "<entity_id>"
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| description | "test-key-full" | Equals |
| models | ["gpt-4"] | Equals |
| subnet | ["10.0.0.0/8"] | Equals |
| quota_plan.quota | 1000000 | Equals |
| rate_limit_policy.enabled | true | Equals |
| entity.id | "<entity_id>" | Equals |
| entity.name | 非空字符串 | NotEmpty |
| quota_plan.balance | 不存在 | NotExists |

---

#### 6.4.3 AK-1-003：导入外部 key（正常参数）

##### 设计思路

验证传入外部 `key` 时，返回的 `key` 与传入值一致。

##### 前提数据准备

无

##### 执行步骤

1. 发送 POST 请求，`key=my-imported-key-001`。
2. 验证返回 `Data.key` 等于传入值。

##### 请求参数

```json
{
    "description": "test-key-import",
    "key": "my-imported-key-001"
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| key | "my-imported-key-001" | Equals |

---

#### 6.4.4 AK-1-004：导入重复 key（异常参数）

##### 设计思路

验证传入已存在的外部 `key` 时返回 422。

##### 前提数据准备

已用同一 key 创建 API-Key。

##### 执行步骤

1. 发送 POST 请求，使用重复的 `key`。
2. 验证返回错误码。

##### 请求参数

```json
{
    "description": "test-key-dup",
    "key": "my-imported-key-001"
}
```

##### 预期返回结果

**ErrNum**：422  
**ErrMsg**：key 已存在的错误信息  
**Data**：null

---

#### 6.4.5 AK-1-005：缺少 description（必填校验）

##### 设计思路

验证 `description` 为必填字段。

##### 前提数据准备

无

##### 执行步骤

1. 发送 POST 请求，Body 为空对象。
2. 验证返回错误码。

##### 请求参数

```json
{}
```

##### 预期返回结果

**ErrNum**：422  
**ErrMsg**：包含 "description" 的错误信息  
**Data**：null

---

#### 6.4.6 AK-1-006：非法 key 字符

##### 设计思路

验证导入的 `key` 只能包含字母、数字、`-`、`_`。

##### 前提数据准备

无

##### 执行步骤

1. 发送 POST 请求，`key` 包含非法字符（如 `@`）。
2. 验证返回错误码。

##### 请求参数

```json
{
    "description": "test-key-bad-char",
    "key": "invalid@key"
}
```

##### 预期返回结果

**ErrNum**：422  
**ErrMsg**：包含 key 非法的错误信息  
**Data**：null

---

#### 6.4.7 AK-1-007：非法 subnet

##### 设计思路

验证 `subnet` 数组中的每个元素必须是合法 CIDR 或 `"*"`。

##### 前提数据准备

无

##### 执行步骤

1. 发送 POST 请求，`subnet` 包含非法字符串。
2. 验证返回错误码。

##### 请求参数

```json
{
    "description": "test-key-bad-subnet",
    "subnet": ["not-a-cidr"]
}
```

##### 预期返回结果

**ErrNum**：422  
**ErrMsg**：包含 subnet 非法的错误信息  
**Data**：null

---

#### 6.4.8 AK-1-008：quota_plan 非法 unit

##### 设计思路

验证 `quota_plan.unit` 仅支持 `total_token`。

##### 前提数据准备

无

##### 执行步骤

1. 发送 POST 请求，`quota_plan.unit` 为非法值。
2. 验证返回错误码。

##### 请求参数

```json
{
    "description": "test-key-bad-unit",
    "quota_plan": {
        "unlimited": false,
        "quota": 100,
        "unit": "invalid_unit"
    }
}
```

##### 预期返回结果

**ErrNum**：422  
**ErrMsg**：包含 unit 非法的错误信息  
**Data**：null

---

#### 6.4.9 AK-1-009：rate_limit_policy 非法 window_minutes

##### 设计思路

验证 `rate_limit_policy.rules.tpm[].window_minutes` 取值范围为 1-360。

##### 前提数据准备

无

##### 执行步骤

1. 发送 POST 请求，`window_minutes=0`。
2. 验证返回错误码。

##### 请求参数

```json
{
    "description": "test-key-bad-window",
    "rate_limit_policy": {
        "enabled": true,
        "rules": {
            "tpm": [
                {"name": "t1", "model": "*", "window_minutes": 0, "max_tokens": 100, "step_minutes": 1}
            ]
        }
    }
}
```

##### 预期返回结果

**ErrNum**：422  
**ErrMsg**：包含 window_minutes 非法的错误信息  
**Data**：null

---

#### 6.4.10 AK-1-010：route_rules 规则名称重复（合法性条件）

##### 设计思路

验证 `route_rules.rules` 内规则名称必须唯一。

##### 前提数据准备

无

##### 执行步骤

1. 发送 POST 请求，`route_rules.rules` 包含两条同名规则。
2. 验证返回错误码。

##### 请求参数

```json
{
    "description": "test-key-dup-rule",
    "route_rules": {
        "enabled": true,
        "rules": [
            {
                "name": "dup",
                "Cond": "default_t()",
                "targets": [
                    {"ClusterName": "c1", "Weight": 100}
                ]
            },
            {
                "name": "dup",
                "Cond": "default_t()",
                "targets": [
                    {"ClusterName": "c2", "Weight": 100}
                ]
            }
        ]
    }
}
```

##### 预期返回结果

**ErrNum**：422  
**ErrMsg**：包含规则名称重复的错误信息  
**Data**：null

---

#### 6.4.11 AK-1-011：创建 API-Key 并指定 RMB 配额（正常参数）

##### 设计思路

验证 `quota_plan.unit=RMB` 时可使用小数配额，且创建后余额 `remaining` 等于配额。

##### 前提数据准备

无

##### 执行步骤

1. 发送 POST 请求，`quota_plan.unit=RMB`、`quota=1234.5678`。
2. 验证返回 `quota_plan.unit=RMB`、`quota=1234.5678`。
3. 调用 quota-plan 接口，验证 `balance.remaining=1234.5678`、`balance.used=0`。

##### 请求参数

```json
{
    "description": "test-key-rmb-quota",
    "quota_plan": {
        "unlimited": false,
        "quota": 1234.5678,
        "unit": "RMB",
        "reset_period": "monthly"
    }
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| quota_plan.unit | "RMB" | Equals |
| quota_plan.quota | 1234.5678 | Equals |
| quota_plan.balance | 不存在 | NotExists |

---

#### 6.4.12 AK-1-012：并发创建 API-Key（并发安全，未启用）

##### 设计思路

验证 Issue #80 修复后，多个并发 POST `/open-api/v1/api-keys` 请求不会生成重复 ID，也不会触发 422 Duplicate id 或 500。设计使用 50 个 goroutine 同时发送最小参数创建请求，收集返回的 `id` 并校验唯一性。

> **未启用原因**：当前集成测试环境使用 SQLite 文件数据库，50 并发写会导致数据库锁竞争超时，测试无法稳定运行。Issue #80 的并发正确性由 DAO 层单元测试 `TestTAPIKeyIDSeqAllocate_Concurrent`（50 goroutine）覆盖；生产环境使用 MySQL 行锁，可支撑更高并发。

##### 前提数据准备

无

##### 执行步骤

1. 启动 `concurrency` 个 goroutine（默认 50）。
2. 每个 goroutine 同时 POST `/open-api/v1/api-keys`，`description` 带唯一索引。
3. 等待所有 goroutine 完成。
4. 断言所有响应 `ErrNum=200`。
5. 断言返回的 `id` 数量为 `concurrency` 且互不相同。
6. 断言所有 `id` 均符合 `api-key-{seq}` 格式。

##### 请求参数

```json
{
    "description": "concurrent-test-key-{idx}"
}
```

##### 预期返回结果

**ErrNum**：200（全部请求）
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| id | 非空字符串，格式 `api-key-%d` | RegexMatch |
| 所有请求的 id | 互不相同 | Unique |

---

#### 6.4.13 AK-1-013 ~ AK-1-017：RMB 配额小数位边界（issue #293）

##### 设计思路

`unit=RMB` 时 `quota` 的小数位按调用方提交的十进制表示统计，上限 8 位。修复前
`lib/validate` 用 `v*1e8` 缩放后与整数比较（阈值 1e-9），会把 `0.14`、`600.1234` 这类合法金额判为
「超过 8 位小数」并返回 422，因此本组用「修复前必失败」的值做回归锚点。

##### 执行步骤与预期

| TC | 请求 `quota` | 预期 ErrNum | 预期数据 |
|----|--------------|-------------|----------|
| AK-1-013 | `0.14` | 200 | `quota_plan.quota` 与 `balance.remaining` = 0.14（误差 ≤ 1e-8），`used=0` |
| AK-1-014 | `600.1234` | 200 | 回读与写入一致（误差 ≤ 1e-8） |
| AK-1-015 | `1000.12345678` | 200 | 回读与写入一致（误差 ≤ 1e-8） |
| AK-1-016 | `100.123456789` | 422 | `ErrMsg` 含 `decimal places` |
| AK-1-017 | `90000000.00000001` | 422 | `ErrMsg` 含 `must be <=`（小数位合法时落到上限校验） |

正例经 `POST /open-api/v1/api-keys` 创建后，用 `GET /open-api/v1/api-keys/{id}/quota-plan` 回读校验；
用例按 LIFO 删除所创建的 API-Key。

---

## 7. 查询 API-Key 列表

### 7.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | API-Key |
| 接口名称 | 查询 API-Key 列表 |
| 方法 | GET |
| 路径 | `/open-api/v1/api-keys` |
| 说明 | 分页列表，支持全表筛选/排序，quota_plan 含 balance |

### 7.2 接口参数说明

#### 7.2.1 请求参数

##### Query 参数

| 参数名 | 类型 | 必填 | 说明 |
|--------|------|------|------|
| page | int | N | 页码，默认 1；必须 >0，否则 422 |
| page_size | int | N | 每页条数，默认 20，最大 100；范围 1-100，否则 422 |
| enabled | bool | N | 是否启用过滤（`api_keys.enable`） |
| entity_id | string | N | 按挂载的 Entity ID 精确过滤；长度 ≤64 字节，否则 422 |
| unlimited_quota | bool | N | 按 Key 级 `api_keys.unlimited_quota` 标志过滤（区别于 `quota_plan_unlimited`） |
| id | string | N | 按 API-Key 标识 `id` 子串模糊过滤；长度 ≤255 字节（按 `len` 计），否则 422；空串忽略 |
| key | string | N | 按完整 Key 明文精确哈希匹配（`api_key_hash`），不做子串；长度 ≤255 字节，否则 422；与 `key_suffix` 非空互斥（同时非空 422）；空串忽略 |
| key_suffix | string | N | 按 Key 明文末尾 4 个字符精确等值匹配（`key_suffix` 列），可能返回多条同尾候选；非空时必须恰好 4 字节且不含空白字符（否则 422）；与 `key` 非空互斥（同时非空 422）；空串忽略 |
| description | string | N | 按 `description` 子串模糊过滤；长度 ≤512 字节，否则 422；空串忽略 |
| quota_plan_unlimited | bool | N | 按关联 `quota_plans.unlimited` 过滤：`true` 匹配已挂载无限配额计划；`false` 匹配计划 `unlimited=false` 或未挂载配额计划（`quota_plan_id IS NULL`）的 Key |
| rate_limit_policy_enabled | bool | N | 按关联 `rate_limit_policies.enabled` 过滤：`true` 匹配已挂载启用策略；`false` 匹配策略 `enabled=false` 或未挂载限流策略（`rate_limit_policy_id IS NULL`）的 Key |
| entity_name | string | N | 按挂载 Entity 的 `name` 子串模糊过滤；未挂载 Entity 的行不匹配；长度 ≤512 字节，否则 422；空串忽略 |
| sort_by | string | N | 排序字段白名单：`id`、`description`、`enabled`、`create_time`；不传默认 `inner_id ASC`；白名单外返回 422 |
| sort_order | string | N | 排序方向 `asc`/`desc`（大小写不敏感，默认 `asc`）；非 asc/desc 或仅传 `sort_order` 未传 `sort_by` 时返回 422 |

#### 7.2.2 返回数据字段

| 参数名 | 类型 | 说明 |
|--------|------|------|
| list | []APIKey | API-Key 列表（关联对象完整返回） |
| pagination | object | 分页信息 |
| pagination.page | int | 当前页码 |
| pagination.page_size | int | 每页条数 |
| pagination.total | int | 满足过滤条件的总条数（服务端通过 `COUNT(*)` 计算，与分页无关） |

> - 列表元素 `quota_plan` 包含 `balance` 字段（由 model 层批量读取 Redis 实时填充）。
> - 列表元素完整返回 `quota_plan`/`rate_limit_policy`/`route_rules`/`entity`，嵌套内容应与详情 `GET /api-keys/{id}` 一致。
> - 列表不返回顶层 `remaining_quota` 字段，剩余额度统一读取 `quota_plan.balance.remaining`（issue #337 契约，见 `api-keys.md` §2.2）。
> - 所有非空筛选参数取 AND（`key` 与 `key_suffix` 互斥除外）；过滤在数据库全表执行后再分页，`pagination.total` 始终为满足全部过滤条件的总条数。
> - 列表元素**不包含** `key_suffix` 字段（它只是数据库检索辅助列）；`key` 在系统管理员下为明文、系统只读角色下为 `xmask.Secret` 掩码（首尾可见部分与尾 4 位仍保留）。
> - 模糊 `LIKE` 参数化绑定（输入中 `%`/`_` 为 LIKE 通配符，但 `key` 的 `=` 哈希等值不受通配符影响）；所有参数错误返回 **ErrNum=422**，不执行写操作。

### 7.3 测试场景总览

| 编号 | 场景 | 测试类型 | 简要说明 |
|------|------|---------|---------|
| AK-2-001 | 列表返回包含 balance | 正常参数 | balance.used + balance.remaining = quota |
| AK-2-002 | 列表分页参数 | 边界值 | page=1&page_size=1 |
| AK-2-003 | 按 enabled 过滤 | 正常参数 | 仅返回指定状态 |
| AK-2-004 | 无分页参数时的默认分页 | 默认行为 | 无参时 page=1/page_size=20，list ≤20（#303） |
| AK-2-005 | 相邻页不重复 | 分页一致性 | page=1/page_size=1 与 page=2/page_size=1 的 id 不同（#303） |
| AK-2-006 | 非法分页值仍返回 422 | 异常参数 | page=0/-1、page_size=0/101 均 422 且文案归因字段（#303） |
| AK-2-007 | 过滤条件下 total 与 list 一致 | 过滤一致性 | enabled=false/true 时 total=过滤后总数（#303） |
| AK-2-008 | 组合过滤与多页 total 一致性（COUNT(*) 口径） | 过滤/分页矩阵 | entity_id + enabled + unlimited_quota 组合下多页 total 稳定、ID 集合精确无重无漏（#337） |
| AK-2-009 | 批量预加载嵌套字段与详情一致且不含 remaining_quota | 响应契约一致性 | RMB/TPM/RPM/batch_limits/route_rules/entity 与详情逐项相等；不返回顶层 remaining_quota（#337） |
| AK-2-010 | 批量实时余额读取与欠费口径 | 数值口径回归锁 | 两个 key 不同 Redis 剩余量及欠费（remaining 为负）下 used/remaining 口径与详情一致（#337/#1476） |
| AK-2-011 | 超 20 条时无分页参数仍默认 20 条且跨页不重复 | 默认分页边界 | 25 条数据无参请求只返回 20 条、total=25，page=2 补余下 5 条且无重复（#303/#337） |
| AK-2-012 | 列表 SQL 查询条数常数级性能锁（sql_access 指标） | 性能回归锁 | 通过 sql_access 指标断言每次列表请求分页 SELECT=1、COUNT(*)=1、4 类关联 IN 各=1，且 page_size=1 与 20 完全相同（#337） |
| AK-2-013 | 列表 Redis 命令数增量与页大小无关（批量 MGET） | 性能回归锁 | 通过 miniredis CommandCount 断言 5 次请求总 Redis 命令增量不随页大小（1 vs 20）线性增长，证明消除逐 key GET（#337） |
| AK-2-014 | `id`/`description` 跨页模糊筛选、AND 组合与 `total` 口径 | 跨页过滤矩阵 | 目标行分布在默认顺序第 2 页，按描述/标识模糊仍能跨页全中；多条件 AND 翻页 total 恒定且各页 ID 并集精确等于期望集合（#341） |
| AK-2-015 | 完整 `key` 精确匹配与片段/通配/空串边界 | 查询矩阵与形状契约 | 完整 Key 哈希精确命中 1 条；片段或带 `%` 输入 0 条（等值非 LIKE）；空串忽略；空结果返回 `list+pagination` 而非单对象（#341） |
| AK-2-016 | `key_suffix` 尾 4 多候选分页、组合过滤与 PATCH 保留尾号 | 尾号检索/部分更新 | 同尾 4 不同前缀的多把 Key 全部命中且 total 可 >1；与 `description` 取 AND；响应元素不含 `key_suffix`；PATCH 只改描述后原尾号仍能搜到（#341 + skill 家族 1） |
| AK-2-017 | 只读角色 `key_suffix` 检索与 `key` 掩码边界 | 角色权限与脱敏 | 只读用户可直接按页面可见尾 4 搜到 Key（返回 `key` 仍为掩码且含尾 4）；按完整掩码串查 `key` 0 命中、按完整明文查命中但返回掩码；正文不泄露明文（#341） |
| AK-2-018 | 新筛选/排序参数 422 非法矩阵、防明文泄漏与回读零变更 | 负向参数矩阵 | 各字符串长度边界±1/多字节字节口径、`key_suffix` 长度与空白、互斥、排序白名单与方向全矩阵；422 消息归因且不含完整 Key 明文；每次 4xx 后回读数据零变更（skill 家族 3/4/7） |
| AK-2-019 | 关联筛选与 NULL 外键、`quota_plan_unlimited` 与 `unlimited_quota` 区分 | 关联过滤矩阵 | `true`/`false` 覆盖未挂载外键 NULL 分支、`entity_name` 模糊排除未挂载行；K 级 `unlimited_quota` 与计划级 `quota_plan_unlimited` 互不混淆；未命中返回空数组（#341 + skill 家族 11） |
| AK-2-020 | 服务端排序全表生效与跨页稳定性 | 排序跨页矩阵 | 字典序最小的目标行放在第 2 页，按 `description`/`id` 排序后必须出现在第 1 页（证明非当页排序）；`enabled` 大量同值翻页靠 `inner_id` tie-breaker 无重无漏；`create_time` 白名单可用（#341） |
| AK-2-021 | 独立实例重启时自动回填存量 `key_suffix` | 迁移回填端到端 | SQLite 共享 DB 文件下先用 API 建 Key 再 SQL 置 `key_suffix=''` 模拟存量升级行；重启实例后启动回填自动补齐，HTTP 可按尾 4 搜到且 `created_at` 不变（#341） |
| AK-2-022 | 加密态存储下 Key/尾号检索与筛选 SQL 常数级锁 | 加密检索+性能计数 | 带 keyring 独立实例中确认 `api_key` 落盘为 `enc$v1$` 密文而 `key_suffix` 为明文尾 4，检索正常；用 `sql_access` 指标断言关联筛选预查 SQL 增量每次请求=2（列表与 COUNT 各 1 次窄预查）且不随 `page_size` 增长（#341，无墙钟断言） |

### 7.4 测试场景详细设计

#### 7.4.1 AK-2-001：列表返回包含 balance（正常参数）

##### 设计思路

验证列表接口返回中 `quota_plan` 包含 `balance`，且 `used + remaining = quota`。

##### 前提数据准备

已创建非无限配额 API-Key。

##### 执行步骤

1. 发送 GET 请求到 `/open-api/v1/api-keys`。
2. 验证返回结构和 `quota_plan.balance`。

##### 请求参数

```
page=1&page_size=20
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| list | 数组 | IsArray |
| list[0].quota_plan | 非空对象 | IsObject |
| list[0].quota_plan.balance | 非空对象 | IsObject |
| list[0].quota_plan.balance.used + list[0].quota_plan.balance.remaining | 等于 quota | SumEquals |

---

#### 7.4.2 AK-2-002：列表分页参数（边界值）

##### 设计思路

验证分页参数边界，`page_size=1` 时返回单条记录。

##### 前提数据准备

已创建至少 2 条 API-Key。

##### 执行步骤

1. 发送 GET 请求，`page=1&page_size=1`。
2. 验证 `list` 长度为 1，`pagination.total ≥ 2`。

##### 请求参数

```
page=1&page_size=1
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| list | 长度为 1 | Len=1 |
| pagination.page | 1 | Equals |
| pagination.page_size | 1 | Equals |
| pagination.total | ≥ 2 | Gte |

---

#### 7.4.3 AK-2-003：按 enabled 过滤（正常参数）

##### 设计思路

验证按 `enabled` 过滤后，列表中仅返回指定状态的 API-Key。

##### 前提数据准备

已创建 enabled=true 和 enabled=false 的 API-Key。

##### 执行步骤

1. 发送 GET 请求，`enabled=false`。
2. 验证列表中所有元素的 `enabled` 均为 `false`。

##### 请求参数

```
enabled=false
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| list | 数组 | IsArray |
| list[*].enabled | 全部为 false | Equals |

---

#### 7.4.4 AK-2-004：无分页参数时的默认分页（默认行为，#303）

##### 设计思路

验证 #303 合同：未携带 `page`/`page_size` 时返回默认 `page=1`、`page_size=20`，`list` 长度不超过 20。

##### 前提数据准备

`TestAPIKey_List` 已创建 2 个测试 API-Key。

##### 执行步骤

1. 发送不带 query 的 `GET /open-api/v1/api-keys`。
2. 校验 `pagination` 与 `len(list)`。

##### 请求参数

无。

##### 预期返回结果

- **ErrNum**：200；`pagination.page=1`、`page_size=20`、`total=2`；`len(list) ≤ 20`。

---

#### 7.4.5 AK-2-005：相邻页不重复（分页一致性，#303）

##### 设计思路

验证 `LIMIT/OFFSET` 下推后相邻页不会返回同一条记录。

##### 前提数据准备

至少存在 2 条 API-Key。

##### 执行步骤

1. 分别请求 `page=1&page_size=1` 与 `page=2&page_size=1`。
2. 比较两次返回的 `list[0].id`。

##### 请求参数

`page=1&page_size=1`、`page=2&page_size=1`。

##### 预期返回结果

- **ErrNum**：200；两次 `list` 长度均为 1，且两个 `id` 不相等。

---

#### 7.4.6 AK-2-006：非法分页值仍返回 422（异常参数，#303）

##### 设计思路

默认回填不得放宽严格校验接口的非法值校验；断言错误码与可归因字段文案。

##### 前提数据准备

无。

##### 执行步骤

1. 依次请求 `page=0`、`page=-1`、`page_size=0`、`page_size=101`。
2. 断言 422 及字段相关文案。

##### 请求参数

`{"page":"0"}`、`{"page":"-1"}`、`{"page_size":"0"}`、`{"page_size":"101"}`。

##### 预期返回结果

- 全部 **ErrNum=422**；`ErrMsg` 分别包含 `page must be > 0` 或 `page_size must be between 1 and 100`。

---

#### 7.4.7 AK-2-007：过滤条件下 total 与 list 一致（过滤一致性，#303）

##### 设计思路

`total` 必须统计满足过滤条件的总条数，而非未过滤全表。

##### 前提数据准备

1 个 `enabled=true` 和 1 个 `enabled=false` 的 API-Key（本测试函数基线 fixture）。

##### 执行步骤

1. 分别请求 `enabled=false` 和 `enabled=true`（不传分页参数）。

##### 请求参数

`{"enabled":"false"}`、`{"enabled":"true"}`。

##### 预期返回结果

- **ErrNum**：200；`page=1, page_size=20, total=1`，`len(list)=1` 且元素 `enabled` 与过滤值一致。

---

#### 7.4.8 AK-2-008：组合过滤与多页 total 一致性（过滤/分页矩阵，issue #337）

##### 设计思路

#337 将 `total` 改为 `COUNT(*)`。本用例按集成测试 skill 家族 11（查询/过滤参数矩阵）与口径回归锁要求，验证带多个过滤条件与多页拉取时，`COUNT(*)` 的 WHERE 条件与分页查询完全一致：跨页 `total` 恒定、各页 ID 无重复、全部 ID 并集恰好等于预期的过滤 ID 集合（使用 `ElementsMatch` 精确匹配，不用 `Contains`）。所有请求显式带 `entity_id=<entList>`，与库中其他 fixture 隔离。

##### 前提数据准备

1. 创建唯一 Entity-Type（level=1）与 Entity `entList`，测试结束按「删 API-Key → 删 Entity → 删 Entity-Type」顺序清理。
2. 在 `entList` 下通过 POST `/open-api/v1/api-keys` 创建 25 个 API-Key（编号 `i=0..24`）：`enabled` 取 `i%2==0`（13 个 true、12 个 false），`unlimited_quota` 取 `i%5==0`（5 个 true）。`entity_id` 过滤下 `total` 不受库中其他 key 影响。

##### 执行步骤

1. 请求 `entity_id=<entList>&page_size=10` 的 `page=1/2/3`，收集 3 页 `list` 的 `id` 并记录每页 `pagination.total`。
2. 请求 `entity_id=<entList>&enabled=true&page_size=20`。
3. 请求 `entity_id=<entList>&enabled=true&unlimited_quota=true&page_size=20`。
4. 请求 `entity_id=<entList>&enabled=false&page_size=10` 的 `page=1/2`。

##### 请求参数

见步骤中的各组组合（全部显式包含 `entity_id`）。

##### 预期返回结果

- 全部 **ErrNum=200**：
  - 无额外过滤：三页 `total` 均为 **25**，`len(list)` 依次为 **10、10、5**；25 个 ID 两两不重复且与创建的 25 个 ID 精确相等（`ElementsMatch`）。
  - `enabled=true`：`total=13`，`len(list)=13`，全部元素 `enabled==true`，ID 集合等于预期的 13 个 ID。
  - `enabled=true&unlimited_quota=true`：`total=3`，`len(list)=3`，所有元素同时满足 `enabled==true && unlimited_quota==true`，ID 集合等于预期 3 个 ID（`i=0,10,20`）。
  - `enabled=false`：两页 `total` 均为 **12**，`len(list)` 为 **10、2**，两页 ID 不重复且合并为预期 12 个 ID。

---

#### 7.4.9 AK-2-009：批量预加载嵌套字段与详情一致且不含 remaining_quota（响应契约一致性，issue #337）

##### 设计思路

批量预加载最容易出现的回归是「批量转换与单查转换字段/空值形态不一致」或「map 键映射错对象」。本用例对 3 种形态 key 做列表元素与详情接口的嵌套对象逐字段相等断言（skill 家族 8/9 与反面模式 5：以 `api-keys.md` 数据模型合同为准），覆盖 RMB 四位小数、TPM/RPM/batch_limits、不同 route_rules 规则、entity 摘要及无外键默认占位。同时锁定合同新增的「不返回顶层 `remaining_quota`」。

##### 前提数据准备

1. 在组 fixture 的 Entity-Type 下创建独立 Entity `entFull`（避免影响 `entList` 计数），组结束清理。
2. 创建三个挂载到 `entFull` 的 key：
   - **Key A**：`quota_plan` 设 `{"unlimited":false,"quota":1234.5678,"unit":"RMB","reset_period":"monthly","pass_when_no_enough_quota":true}`；`rate_limit_policy` 设 `enabled=true` 且含 1 条 TPM、1 条 RPM、`max_concurrency=5` 和 `batch_limits={"max_create_rpm":30}`；`route_rules` 设 `enabled=true`、`rules=[{name:"r-a",cond:"default_t()",targets:[{cluster_name:"cluster-a-337",model:"",weight:100}],fallbacks:[]}]`。
   - **Key B**：不同配额 `{"unlimited":false,"quota":500,"unit":"total_token","reset_period":"never"}`，`route_rules` 规则名为 `"r-b"`、集群为 `"cluster-b-337"`，限流策略省略（走默认）。
   - **Key C**：最小创建（只传 `description` 和 `entity_id`），使用默认配额/限流/路由规则。
   - 已核实：`route_rules` 的 `targets[].cluster_name` 不校验必须引用已存在集群（既有 `AK-5-002` 以 `cluster_name="cluster1"` 断言 200，`create_test.go` 亦使用 `"c1"`），可直接使用独立命名的集群名构造非空路由规则。

##### 执行步骤

1. 请求 `GET /open-api/v1/api-keys?entity_id=<entFull>&page_size=20`。
2. 对 Key A/B/C 分别请求详情 `GET /open-api/v1/api-keys/{id}`。
3. 在列表中找到对应 `id` 的元素，与详情逐字段比较 `quota_plan`、`rate_limit_policy`、`route_rules`、`entity`。
4. 检查列表与详情 JSON 中 `"remaining_quota"` 键不存在。
5. 额外断言 Key B 的规则名为 `"r-b"`（非 `"r-a"`），Key A 的 `quota` 数值为 `1234.5678`。

##### 请求参数

列表 `{"entity_id":"<entFull>","page_size":"20"}`；详情 URI `id=<idA|idB|idC>`。

##### 预期返回结果

- 列表与三个详情请求均 **ErrNum=200**。
- 每个 key 的 `list[i].quota_plan` / `rate_limit_policy` / `route_rules` / `entity` 与详情 `Data` 中对应字段 `assert.Equal`（反序列化 map 深度相等）完全相等。
- `list` 与详情中 `remaining_quota` 键均**不存在**（`_, ok := m["remaining_quota"]; assert.False(t, ok)`）。
- Key A 的 `quota_plan.quota` 精确为 `1234.5678`；Key B 的 `route_rules.rules[0].name` 为 `"r-b"`；Key C 的 `route_rules.enabled=false`、`rules` 为空数组、`entity.name` 与 `entFull` 名称一致。

---

#### 7.4.10 AK-2-010：批量实时余额读取与欠费口径（数值口径回归锁，issue #337 / #1476）

##### 设计思路

去掉 `newResponse` 中的 `GetRemainingQuota` 后，余额必须完全依赖 `populateQuotaBalances` 的批量 MGET 结果。用 `sm.SetQuotaRemaining` 直接写入两个不同剩余量（含负数欠费）锁定批量 MGET 映射和 `fillQuotaBalance` 的 #1476 口径，防止批量 map 错位或重复 Redis 读取覆盖 `balance`。

##### 前提数据准备

1. 创建独立 Entity `entBal` 避免干扰其他子用例。
2. 在其下创建两个有限配额 API-Key（`quota_plan={"unlimited":false,"quota":1000,"unit":"total_token","reset_period":"never"}`）。从详情响应取各自明文 `key` 值作为 ownerKey。

##### 执行步骤

1. 调用 `sm.SetQuotaRemaining(keyAValue, 600, "total_token")` 和 `sm.SetQuotaRemaining(keyBValue, -50, "total_token")`。
2. 请求 `GET /open-api/v1/api-keys?entity_id=<entBal>&page_size=20`。
3. 分别断言两个 key 的 `quota_plan.balance`，并与各自详情 `quota_plan.balance` 对比。

##### 请求参数

`{"entity_id":"<entBal>","page_size":"20"}`。

##### 预期返回结果

- **ErrNum=200**；两个 key 均带 `quota_plan.balance`：
  - Key A：`used=400`、`remaining=600`。
  - Key B（欠费 `remaining=-50`）：按 #1476 与 `fillQuotaBalance` 合同，`used=1050`（如实反映超额消耗）、`remaining=0`（对外展示钳零）。
- 列表与详情的 `quota_plan.balance` 完全相等。

---

#### 7.4.11 AK-2-011：超 20 条时无分页参数仍默认 20 条且跨页不重复（默认分页边界，#303/#337）

##### 设计思路

Issue #337 提到老前端不带 `page/page_size` 调列表。合同（`api-keys.md` §2.2）规定无参默认 `page=1/page_size=20`；本用例在数据量（25）超过一页（20）时锁定无参行为，防止回归为「无参返回全量」或「只改了分页元数据却仍返回全量」（skill 家族 12 合同一致性核对）。

##### 前提数据准备

复用 `AK-2-008` 创建的 `entList` 下 25 个 API-Key（`AK-2-011` 在 `AK-2-008` 之后顺序执行，两者共享组级 fixture，由组级 `t.Cleanup` 统一清理）。

##### 执行步骤

1. 请求 `GET /open-api/v1/api-keys?entity_id=<entList>`（**不传** `page` 与 `page_size`）。
2. 请求 `GET /open-api/v1/api-keys?entity_id=<entList>&page=2`（只传 `page`）。
3. 对比两页的 ID 集合与总数元数据。

##### 请求参数

`{"entity_id":"<entList>"}`、`{"entity_id":"<entList>","page":"2"}`。

##### 预期返回结果

- 两次均 **ErrNum=200**：
  - 第一次：`page=1, page_size=20, total=25`，`len(list)=20`（恰好 20 条，证明 `LIMIT` 生效）。
  - 第二次（只传 `page`）：`page=2, page_size=20, total=25`，`len(list)=5`。
  - 两页 20 + 5 个 ID 合并后与 25 个 fixture ID `ElementsMatch`（无重复、无遗漏）。

---

#### 7.4.12 本组用例的数据隔离与清理约定（实现约束）

- 以上 `AK-2-008`~`AK-2-011` 放在 `tests/api_key/list/list_test.go` 的同一组内聚辅助函数中顺序执行，**不调用 `t.Parallel()`**；通过 `entity_id` 过滤与组级独立 Entity 隔离数据。
- 由于 `TestAPIKey_List` 既有的 `AK-2-004`/`AK-2-007` 断言无参/`enabled` 过滤的 `total` 恒为 2，新子用例必须在 `TestAPIKey_List` 内部、`AK-2-007` 断言**之后**执行，并通过组级 `t.Cleanup` 在该测试函数返回前彻底删除新增的 API-Key、Entity、Entity-Type（`DeleteAPIKey` → `DeleteEntity` → `DeleteEntityType`），不得污染同包后续测试函数。
- 只读角色列表/详情掩码由既有 `tests/auth/readonly_admin` 的 `AUTH-16-010`/`AUTH-16-011` 覆盖（走同一个 `newResponse`）；Entity 挂载计数检查由既有 `tests/entity/delete` 的 `E-6-001`（无挂载可删 200）与 `E-6-003`（有挂载 409 且回读 Entity 不变）覆盖，纳入 Phase 9 回归命令。Schema 校验器仅检查声明字段不拒绝额外字段，本次无 schema 字段变更，`APIKeyListItemSchema` 保持不变并在 Phase 8 跑全量 schema 测试确认。

---

#### 7.4.13 AK-2-012：列表 SQL 查询条数常数级性能锁（性能回归锁，issue #337）

##### 设计思路

针对性能优化补做进程级集成验证，断言依据 `api-keys.md` 契约与「SQL 查询次数不随页大小/总量线性增长」的优化目标。**不使用墙钟耗时阈值**（CI 易抖动），改用监控端口的 Prometheus `sql_access` 计数器差值统计真实服务端 SQL 条数。`sql_access` 标签中的 SQL 模板经 `SQLRecord.format()` 归一（`IN(...)` 归一为 `IN(intercept)`），按 `FROM <table>` + 是否含 `count(*)` / `in(` 分类汇总，避免对占位符个数做脆弱匹配。

为消除后台任务与全局 client 干扰，本用例所在独立测试函数 `TestAPIKeyListPerformanceCounts` 通过 `testutil.StartServerWithMonitorAuto("")` 自建带监控端口的独立实例（支持 SQLite 与 `AIAPI_MYSQL_DSN` 下的 MySQL），并使用指向 `smPerf.ServerURL` 的独立 `testutil.Client`；测试结束 `Shutdown` 自动销毁临时库/实例（若 `StartServerWithMonitorAuto` 修改了全局 client URL，在 `t.Cleanup` 中恢复为原 `sm.ServerURL`）。

##### 前提数据准备

1. 在独立实例上创建 1 个 Entity-Type 与 1 个 Entity（本实例库独占，无需担心其他 fixture）。
2. 创建 **25 个**全部带齐 4 类关联的 API-Key：挂载该 Entity，`quota_plan` 为非无限配额（`unlimited=false, quota=10000, unit="total_token"`），`rate_limit_policy.enabled=true` 且含一条 TPM 规则，`route_rules.enabled=true` 且含一条路由规则。先预热 1 次列表请求排除连接池冷启动。

##### 执行步骤

1. 抓取 `http://<MonitorURL>/monitor/metrics` 文本，统计基线：非 count 的 `api_keys` SELECT 条数、`api_keys` 的 `count(*)` 条数、4 张关联表含 `in(` 的 SELECT 条数。
2. 连续发送 K=5 次 `GET /open-api/v1/api-keys?entity_id=<entID>&page=1&page_size=20`，再次抓取并计算增量。
3. 对 `page_size=1` 重复步骤 1~2。

##### 请求参数

`{"entity_id":"<entID>","page":"1","page_size":"20"}` 与 `{"entity_id":"<entID>","page":"1","page_size":"1"}`（各 5 次）。

##### 预期返回结果

- 每次请求均 200；两组（`page_size=20` 与 `page_size=1`）窗口内 SQL 增量全部精确等于 **K=5**：
  - `api_keys` 非 count 列表 SELECT 增量 = **5**（每次请求 1 条分页查询，而非旧实现的 2 条全量重查）；
  - `api_keys` 的 `count(*)` 增量 = **5**（每次请求 1 条 `COUNT(*)`，由已接入 `SQLRecord` 的 `TAPIKeyCount` 上报）；
  - `quota_plans` / `rate_limit_policies` / `route_rules` / `entities` 含 `in(` 的批量 SELECT 增量各 = **5**（每次请求每表恰好 1 次批量 `IN` 查询，且页大小从 1 变 20 时增量完全不变）。

---

#### 7.4.14 AK-2-013：列表 Redis 命令数增量与页大小无关（性能回归锁，issue #337）

##### 设计思路

用嵌入式 `miniredis` 的 `CommandCount()`（累计处理命令总数）测量真实列表请求触发的 Redis 命令数增量，验证余额只走按 `unit` 分组的批量 `MGET`，不再逐 key 发 `GET`。与 SQL 用例共用同一个独立实例和 25 个同单位（`total_token`）有限配额 key，使每次请求只产生 1 个 unit 分组的 1 次 MGET。不使用耗时阈值。

##### 前提数据准备

复用 `AK-2-012` 在独立实例中创建的 25 个非无限配额、同为 `total_token` 单位的 API-Key（先各做一次 `page_size=1` 与 `page_size=20` 预热请求）。

##### 执行步骤

1. 读取 `before20 = smPerf.Redis.CommandCount()`，连续发送 5 次 `page_size=20` 列表请求，读取 `after20`，计算 `delta20 = after20 - before20`。
2. 同样测量 5 次 `page_size=1` 列表请求的 Redis 命令增量 `delta1`。

##### 请求参数

`{"entity_id":"<entID>","page":"1","page_size":"20"}` 与 `page_size=1`（各 5 次）。

##### 预期返回结果

- 每次请求均 200；`delta20` 与 `delta1` 均为 **5**（每次请求 1 条 MGET 批量命令，旧实现仅 `newResponse` 每次请求就会多发最多 20 次单 key GET），且 `delta20 == delta1`（Redis 访问次数与页大小无关）。

---

#### 7.4.15 AK-2-014：`id`/`description` 跨页模糊筛选、AND 组合与 `total` 口径（#341）

##### 设计思路

按 skill 家族 11（查询/过滤参数矩阵）与「筛选作用于全表而非当前页」核心诉求设计。让**只在第 2 页才出现的描述标记**作为搜索词：若筛选仍只作用于默认顺序的前 20 条（或退化为当页过滤），该用例必返回 0 条而暴露缺陷。集合断言一律用 `ElementsMatch`（反面模式 #4：不用 `Contains`）。期望值由 fixture 的已知属性在测试代码中用 `strings.Contains` 独立计算，不读实现结果当期望（skill 家族 12 / 反面模式 #5）。

##### 前提数据准备

1. 在共享实例上通过 `testutil.CreateEntityType(typeName, 1)` 与 `testutil.CreateEntity(name, typeName, "")` 创建独立 Entity-Type 与 Entity `entFuzzy`；`t.Cleanup` 按「删 API-Key → `DeleteEntity` → `DeleteEntityType`」清理。
2. 挂载 `entFuzzy` 创建 25 个 API-Key（下标 `i=0..24`）：
   - `i=0..19`（默认 `inner_id ASC` 顺序前 20 位）：`description = fmt.Sprintf("普通组-%02d", i)`，`enabled = (i%2 == 0)`（10 true、10 false）；
   - `i=20..24`（第 21~25 位，落在默认分页第 2 页）：`description = "特殊标记Desc-专属"`，`enabled = true`。
3. 所有列表请求都显式携带 `entity_id=<entFuzzy>`，与库中其他测试数据隔离；本组与既有 `TestAPIKey_List` 分开放在独立测试函数中顺序执行，不破坏 `AK-2-004/007` 的基线 `total`。

##### 执行步骤

1. 请求 `GET /open-api/v1/api-keys`，Query 带 `entity_id=<entFuzzy>&description=特殊标记`（不传分页参数，默认 `page_size=20`）。
2. 请求 `description=特殊标记&page=2&page_size=20`（匹配数仅 5，第 2 页应为空但 `total` 仍为 5）。
3. 取步骤 1 返回某元素的 `id`，取其最后 4 位作为子串 `idSub`，请求 `entity_id=<entFuzzy>&id=<idSub>&page_size=50`。
4. 请求组合 AND：`entity_id=<entFuzzy>&description=普通组&enabled=true&page_size=6`，依次拉 `page=1` 与 `page=2` 收集各页 ID 与 `total`。
5. 请求空串忽略：`entity_id=<entFuzzy>&description=&id=&page_size=30`。

##### 请求参数

见各步骤的 Query map（`map[string]string` 传入 `Client.Get(path, params)`）。

##### 预期返回结果

- 全部 **ErrNum=200**，顶层返回结构含 `list` 数组与 `pagination` 对象（断言 `data["list"]` 非 nil slice、`data["pagination"]` 非 nil map）。
- 步骤 1：`pagination` 为 `{page:1, page_size:20, total:5}`，`len(list)=5`（若按 `inner_id` 排在默认第 1 页 20 条之外），5 个元素的 `id` 集合与创建的 `i=20..24` 五个 ID `ElementsMatch` 精确相等；每个元素 `strings.Contains(description, "特殊标记")` 为 true。
- 步骤 2：`page=2, page_size=20, total=5`，`len(list)=0`（证明 `total` 不是 `len(list)`）。
- 步骤 3：设预期集合 `expected = { x.id | 25 个 fixture 中 strings.Contains(x.id, idSub) }`（至少含步骤 1 取的那条，长度 ≥1），返回 `total == len(expected)`，返回 ID 集合与 `expected` `ElementsMatch` 且每个返回元素 `id` 均含 `idSub`。
- 步骤 4：预期子集 `expectEnabled = { i | 0<=i<=19 且 i%2==0 }`（共 10 个 ID）。`page=1` 与 `page=2` 两页 `total` 均恒为 **10**，`len(list)` 依次为 **6、4**；两页合并 ID 无重复且与 `expectEnabled` 的 10 个 ID `ElementsMatch`，所有返回元素均 `enabled==true` 且描述含 `"普通组"`。
- 步骤 5：`total=25, len(list)=25`（空字符串参数被忽略，不会把 `id=''` 当成等值条件导致 0 命中）。

---

#### 7.4.16 AK-2-015：完整 `key` 精确匹配与片段/通配/空串边界（#341）

##### 设计思路

锁定 `api-keys.md` §2.2 的契约差异：`key` 是完整 Key 精确哈希匹配而非子串搜索，也不是 LIKE。覆盖正向精确命中、片段不命中、`%` 通配符不生效、空串忽略、未命中分页空数组形态，以及哈希查询与加密配置无关（HMAC 基于明文）。负向/零结果均断言返回分页形状（skill 家族 11：防客户端按单对象解码静默得零值）。

##### 前提数据准备

独立 Entity `entKey`（同组清理），挂载创建 3 个 API-Key（显式导入已知外部 Key，值含 run-scoped 唯一后缀避免与全库其他 key 冲突，仅含字母数字与 `-`）：
- Key A：`key = "ak-imp-" + runID + "-alpha"`
- Key B：`key = "ak-imp-" + runID + "-bravo"`（与 A 共享前缀 `"ak-imp-"+runID`）
- Key C：最小导入另一个唯一 Key `key = "ak-imp-" + runID + "-charlie"`

##### 执行步骤

1. 请求 `?entity_id=<entKey>&key=<KeyA>`。
2. 请求 `?entity_id=<entKey>&key=<KeyA的前半段子串>`（长度约 len/2，非完整 Key）。
3. 请求 `?entity_id=<entKey>&key=`（空串）。
4. 请求 `?entity_id=<entKey>&key=<KeyA前8位>%%%%%%%%`（带多个 `%` 通配字符）。
5. 请求 `?entity_id=<entKey>&key=ak-nonexistent-000000`（不存在完整 Key）。

##### 请求参数

Query map 如上，分页参数可传 `page_size=20` 或不传（默认 20）。

##### 预期返回结果

- 全部 **ErrNum=200**，每条响应顶层 `Data` 都有 `list`（slice 类型）与 `pagination`（map 类型）两个键。
- 步骤 1：`total=1, len(list)=1`，元素 `id` 等于 Key A 的 ID，`key` 等于 Key A 明文（测试默认 `SkipTokenValidate` 下默认管理员身份为明文），且元素中不含 `key_suffix` 键。
- 步骤 2：`total=0, len(list)=0`（片段 Key 不能模糊命中）。
- 步骤 3：空串忽略，`total=3, len(list)=3`（Key A/B/C 全部返回）。
- 步骤 4：`total=0, len(list)=0`（`%` 在 `key_hash` 等值比较中不具 LIKE 通配含义）。
- 步骤 5：`total=0, list=[]`（`list` 为长度为 0 的非 null 数组或长度 0 slice，`total=0`）。

---

#### 7.4.17 AK-2-016：`key_suffix` 尾 4 多候选分页、组合过滤与 PATCH 保留尾号（#341）

##### 设计思路

覆盖尾号检索三个核心契约点：① 尾 4 可能重复，返回多候选列表且 `total` 准确；② 尾号列在写路径由明文 Key 派生且与 `id`/`description` 等条件 AND 组合；③ 响应 JSON 不暴露辅助列 `key_suffix`。同时按 skill 家族 1（PATCH 省略字段保留原值）做集成级校验：`UpdateAPIKey` 写路径为 `key_suffix` 新增了列写入，必须验证只改描述时不会误清空 `key_suffix` 或 `key`。创建后直读 DB 校验 `key_suffix` 列与明文尾 4 一致（`testutil.OpenDB`，MySQL/SQLite 双后端通用）。

##### 前提数据准备

独立 Entity `entSuffix`（同组清理），通过 POST `/open-api/v1/api-keys` 显式导入 4 个 Key：
- K1：`key = "ak-suf-a-" + runID + "-zz41"`（尾 4 `zz41`），`description = "尾号组A1"`，默认 `enabled=true`；
- K2：`key = "ak-suf-b-" + runID + "-zz41"`（尾 4 也是 `zz41`），`description = "尾号组A2"`；
- K3：`key = "ak-suf-c-" + runID + "-ww99"`（尾 4 `ww99`），`description = "尾号组B"`；
- K4：`key = "ak-suf-d-" + runID + "-zz41"`（尾 4 也是 `zz41`），`description = "其他分组描述"`（故意不含 `"尾号组"`）。

##### 执行步骤

1. 用 `testutil.OpenDB(t, sm)` 查询这 4 个 `id` 在 `api_keys` 表中的 `key_suffix` 列值（`db.Query` 后 `Close` 游标）。
2. 请求 `?entity_id=<entSuffix>&key_suffix=zz41&page_size=20`。
3. 请求 `?entity_id=<entSuffix>&key_suffix=zz41&page_size=2` 的 `page=1` 和 `page=2`。
4. 请求 `?entity_id=<entSuffix>&key_suffix=zz41&description=尾号组`。
5. 对 K1 发送 `PATCH /open-api/v1/api-keys/{K1.id}`，Body 只含 `{"description": "尾号组A1-已改"}`（不传 `key`），然后再请求 `?entity_id=<entSuffix>&key_suffix=zz41&description=已改`，并回读 `GET /api-keys/{K1.id}` 详情。
6. 请求 `?entity_id=<entSuffix>&key_suffix=ww99`。

##### 请求参数

如上各 Query map 与 PATCH Body。

##### 预期返回结果

- 步骤 1（DB 直查）：K1/K2/K4 行的 `key_suffix` 均为 `"zz41"`，K3 为 `"ww99"`（写入路径正确落库）。
- 步骤 2：**ErrNum=200**，`total=3, len(list)=3`，ID 集合与 `{K1, K2, K4}` 的 ID `ElementsMatch`；每个元素 `strings.HasSuffix(key, "zz41")` 为 true（因为页面看到的就是完整 Key 或含尾 4 的掩码），且每个元素 JSON map **不含 `"key_suffix"` 键**（`_, ok := item["key_suffix"]; assert.False(t, ok)`）。
- 步骤 3：`page=1` 时 `total=3, len(list)=2`；`page=2` 时 `total=3, len(list)=1`；两页 ID 不重复且合并与 `{K1,K2,K4}` `ElementsMatch`。
- 步骤 4：`total=2`，ID 集合精确等于 `{K1, K2}`（K4 尾号相同但描述不含 `"尾号组"`，被 AND 条件排除，证明多条件是交集）。
- 步骤 5：PATCH 返回 **ErrNum=200**；随后 `key_suffix=zz41&description=已改` 返回 `total=1` 且 ID 为 K1；详情 `GET /api-keys/{K1.id}` 中 `key` 仍等于 K1 原始明文（未被清空）、`description` 为新值。
- 步骤 6：`total=1, len(list)=1`，ID 为 K3，`key` 以 `"ww99"` 结尾。

---

#### 7.4.18 AK-2-017：只读角色 `key_suffix` 检索与 `key` 掩码边界（#341）

##### 设计思路

`key_suffix` 对只读角色最重要的价值是「他们看不到完整明文，只看到掩码，但仍能按页面可见尾 4 位搜到自己的 Key」。在共享 `sm` 实例上自包含创建只读用户并登录拿 Session Key（复用 `readonly_admin` 已验证的机制），用**局部拷贝的 `Client`**（复制 `*testutil.GetClient()` 结构体值，仅覆盖副本的 `Headers`，不改全局 Header/BaseURL）发送只读请求，避免凭证泄漏污染同包其他用例。断言以 `api-keys.md` 的 `xmask.Secret` 合同口径为准。

##### 前提数据准备

1. 独立 Entity `entRO`（同组清理），通过管理员 client 导入 2 个尾 4 均为 `rw77`、不同前缀的唯一 Key（如 `ak-ro-a-<runID>-rw77` 与 `ak-ro-b-<runID>-rw77`）。
2. 用管理员 client 调 `POST /open-api/v1/auth/users` 创建角色为 `system_admin_readonly` 的临时用户（`user_name` 用 `testutil.UniqueUserName()`，密码沿用 `readonly_admin_test.go` 中已验证合法的常量 `"password@123"`），再调 `POST /open-api/v1/auth/session-keys` 用该用户名密码登录，从 `Data.session_key` 取会话凭证。`t.Cleanup` 调 `DELETE /open-api/v1/auth/users/{user_name}`（接受 200/404）清理用户。
3. 局部只读 client：复制 `*testutil.GetClient()`，设置 `Headers = map[string]string{"Authorization": "Session " + sessionKey}`。

##### 执行步骤

1. 管理员 client 请求 `?entity_id=<entRO>&key_suffix=rw77`（基线对照）。
2. 只读 client 请求 `?entity_id=<entRO>&key_suffix=rw77`。
3. 只读 client 请求 `?entity_id=<entRO>&key=<步骤2返回元素中的掩码key字符串>`（模拟用户复制页面完整掩码串去搜 `key`）。
4. 只读 client 请求 `?entity_id=<entRO>&key=<第1把Key完整明文>`。
5. 只读 client 请求 `?entity_id=<entRO>&key_suffix=rw77&page=1&page_size=1`（只读分页仍生效，`total` 口径一致）。

##### 请求参数

见各步骤 Query map（局部 client 均带 `Session` Header）。

##### 预期返回结果

- 步骤 1、2 均 **ErrNum=200**，`total=2, len(list)=2`，两次返回的 `id` 集合 `ElementsMatch` 相等（同一尾号过滤对管理员与只读角色命中同一数据集）。
- 步骤 2 每个元素的 `key` 等于 `xmask.Secret` 规则结果（长度 >8 时为 `plain[:4] + "********" + plain[len(plain)-4:]`），保留尾 4 `"rw77"`，且**不等于**原明文、也不含原明文的中间段；将整个响应 `resp.Data` 转为字符串断言**不包含**两把 Key 的完整明文（脱敏防泄漏断言）。元素中不含 `key_suffix` 键。
- 步骤 3：按掩码串查 `key` → **ErrNum=200**，`total=0, len(list)=0`（合同明确输入掩码展示串不命中，且不报错）。
- 步骤 4：按完整明文查 `key` → **ErrNum=200**，`total=1, len(list)=1`，`id` 为第 1 把 Key，但返回 `key` 字段仍为掩码（`strings.Contains(key, "********")` 或对应长度掩码形态，不等于明文）。
- 步骤 5：`total=2, len(list)=1`，元素掩码正常（证明 `COUNT(*)` 与掩码/分页互不干扰）。

---

#### 7.4.19 AK-2-018：新筛选/排序参数 422 非法矩阵、防明文泄漏与回读零变更（#341）

##### 设计思路

按 skill 家族 4（非法值矩阵 + 错误归因）与家族 3（4xx 拒绝后回读零变更）、家族 7（敏感信息不泄露）设计。覆盖 `api-keys.md` §2.2 中每一条新参数校验规则（长度上限用边界 `max` 与 `max+1`、多字节字符按字节 `len` 口径、`key_suffix` 4 字节与非空白、互斥、`sort_by` 白名单、`sort_order` 取值与依赖关系）。每组 422 后回读固定基线集合，断言 ID 列表、`total` 与 fixture 元素的 `description`/`update_time`/`enabled`/`key` 完全不变。集合断言用 `ElementsMatch`；长度超限时错误消息不得包含完整输入的 Key 明文（防明文进入错误消息/审计/日志）。同时放正面对照证明接口未过度拒绝。

##### 前提数据准备

独立 Entity `entNeg`，挂载创建 3 个基线 Key（记录各自的 `id`、`description`、`enabled`、`key` 和详情 `GET /api-keys/{id}` 快照，包含已知外部 Key `longKeyInput := strings.Repeat("K", 255)` 用于超长错误消息明文泄漏检查——用一个 256 字节的自定义字符串 `strings.Repeat("K", 256)` 作为 `key` 查询参数发 422 即可，不必创建 256 字节 Key）。基线快照：请求 `?entity_id=<entNeg>&page_size=50` 得 `baseTotal` 与各元素关键字段 map。

##### 执行步骤

1. 逐条执行下表全部负向请求（共约 26 组），每收到一个 422 后立即执行一次基线回读 `GET /api-keys?entity_id=<entNeg>&page_size=50`。
2. 执行正向边界与合法对照组（表中「正面对照」行）。
3. 最后再次回读基线快照并对比步骤 1 之前的快照。

负向矩阵（期望 **ErrNum=422**）：

| 分组 | Query 参数 | 期望 `ErrMsg` 包含 |
|------|------------|-------------------|
| 长度超限 | `id=` + 256 个 `'a'` | `id` |
| 长度超限 | `key=` + 256 个 `'K'`（敏感明文泄漏样本） | `key`；**额外断言 `ErrMsg` 不包含该 256 字符串，也不包含前 40 位连续子串** |
| 长度超限 | `description=` + 171 个 `'中'`（513 字节） | `description` |
| 长度超限 | `entity_name=` + 171 个 `'中'`（513 字节） | `entity_name` |
| `key_suffix` 非法 | `key_suffix=abc`（3 字节） | `key_suffix` |
| `key_suffix` 非法 | `key_suffix=abcde`（5 字节） | `key_suffix` |
| `key_suffix` 非法 | `key_suffix=a bc`（4 字节含内部空格） | `key_suffix` |
| `key_suffix` 非法 | `key_suffix=abcd `（尾部空格） | `key_suffix` |
| `key_suffix` 非法 | `key_suffix=ab\tc`（恰 4 字节但含 tab 控制空白字符） | `key_suffix` |
| `key_suffix` 非法 | `key_suffix=中文ab`（多字节超 4 字节） | `key_suffix` |
| 互斥 | `key=ak-full-valid&key_suffix=3m7p` | `key`、`key_suffix`（两者互斥语义归因） |
| `sort_by` 非白名单 | `sort_by=api_key`（密文列） | `sort_by` |
| `sort_by` 非白名单 | `sort_by=key` | `sort_by` |
| `sort_by` 非白名单 | `sort_by=key_suffix`（辅助列） | `sort_by` |
| `sort_by` 非白名单 | `sort_by=quota_plan_used`（Redis 派生列） | `sort_by` |
| `sort_by` 非白名单 | `sort_by=quota_plan_unlimited` / `rate_limit_policy_enabled` / `entity_name`（三个关联筛选列逐个测） | `sort_by` |
| `sort_by` 非白名单 | `sort_by=id desc; DROP TABLE api_keys--`（SQL 注入拼接尝试） | `sort_by` |
| `sort_order` 非法 | `sort_by=id&sort_order=up` | `sort_order` |
| `sort_order` 非法 | `sort_by=id&sort_order=asc%20desc`（`"asc desc"`） | `sort_order` |
| 缺依赖 | `sort_order=desc`（不传 `sort_by`） | `sort_order` |

正面对照（期望 **ErrNum=200**）：

- `id` 长度恰 255（`strings.Repeat("a",255)`，允许 0 命中但须 200）；`description` 恰 512 字节（`strings.Repeat("中",170)+"aa"`，允许 0 命中）。
- `key_suffix=`（空串，配合 `entity_id=<entNeg>`）→ 200 且 `total` 等于基线 `baseTotal`（空串忽略）。
- `key=ak-full-valid&key_suffix=`（`key_suffix` 空串不与 `key` 构成冲突）→ 200。
- `key_suffix=zz41` 或非字母纯字符如 `"-_x1"`（4 字节无空白）→ 200（不限制为纯字母）。
- `sort_by` 白名单四个值 `id`、`description`、`enabled`、`create_time`（分别搭配或不搭配 `sort_order=DESC` 大写）→ 全部 200。

##### 请求参数

Query map（`url.Values` 编码，避免手工拼接空格/制表符出错）。

##### 预期返回结果

- 所有负向请求：HTTP 层返回受控 4xx（**ErrNum=422**，绝不出现 500），`ErrMsg` 含上表对应字段名子串；超长 `key` 的 `ErrMsg` 不含输入明文片段（防敏感信息回显）。
- 每个 422 后的基线回读均 **ErrNum=200**：`total` 等于 `baseTotal`，`list` 中所有元素的 `id` 集合与基线 `ElementsMatch` 相同，逐元素比较 `description`、`enabled`、`key`、`update_time` 与基线**逐字段相等**（4xx 零副作用，也未误删/误改数据，攻击串 `DROP TABLE` 未执行）。
- 所有正面对照均 **ErrNum=200** 且返回标准 `list`+`pagination` 结构。

---

#### 7.4.20 AK-2-019：关联筛选与 NULL 外键、`quota_plan_unlimited` 与 `unlimited_quota` 区分（#341）

##### 设计思路

按 skill 家族 11 做完整参数矩阵。两个最易错的语义点要用精确 fixture 锁死：① `quota_plan_unlimited` 查的是关联计划 `quota_plans.unlimited`，而既有 `unlimited_quota` 查 `api_keys.unlimited_quota`，构造「Key 级标志 true 但计划非无限」和「计划无限但 Key 级 false」两个反向样本；② 前端显示「有限」/「未启用」包含外键为 NULL 的行，后端 `false` 筛选必须包含 `IS NULL` 分支（用 `testutil.OpenDB` 将特定行外键直接 UPDATE 为 NULL，精确构造无外键行，避免依赖创建接口默认是否建关联计划的实现细节）。Entity 名称模糊用 run-scoped 独特子串，避免与库中其他 Entity 撞名。**注意 Entity `name` 本身受 #308 字符集校验（只允许 ASCII 字母/数字/`-`/`_` 等，不允许中文）**，因此 Entity 名称使用 ASCII（如 `"TailFilter" + nameFragA`，其中 `nameFragA := "alphateam" + runID`），`entity_name` 参数分别测 ASCII 子串命中与非 ASCII 子串返回 0 命中。

##### 前提数据准备

创建独立 Entity-Type 与两个 Entity：
- `entA`，`name = "TailFilter" + nameFragA`（其中 `nameFragA := "alphateam" + runID` 为 ASCII 独特子串，仅 `entA` 包含）；
- `entB`，`name = "OtherTeam" + runID`。

5 个 Key 的 `description` 统一带一个 run-scoped 唯一标记片段 `descFrag5 := "关联矩阵组" + runID`（查询时用 `description=<descFrag5>` 即可在**全表范围内只命中本组 5 个 Key**，天然同时覆盖挂载与未挂载 `entity_id=NULL` 的行，无需按 Entity 拆分求交集，直接精确断言 `total` 与 `list`）。Entity 名称 `nameFragA` 在库中也唯一（含 runID）。

创建 5 个 Key 时用显式 Body 确保关联外键非空的基础形态，再用 `testutil.OpenDB` 按 `api_keys.id`（业务唯一 ID，`WHERE id = ?`）把需要置 NULL 的行精确 UPDATE 成 NULL，同时把 K2 的策略行 `enabled` 置 0：

| Key | `api_keys.unlimited_quota`（Key 级标志，显式传） | 关联计划 `quota_plans.unlimited` | 关联策略 `rate_limit_policies.enabled` | 挂载 `entity_id` |
|-----|-----|-----|-----|-----|
| K1 | `true`（创建时显式传 `unlimited_quota:true`） | `false`（创建传非无限 `quota_plan`） | `true`（创建传 `rate_limit_policy.enabled=true` + 1 条 TPM 规则） | `entA` |
| K2 | `false`（默认） | `true`（创建传 `unlimited=true` 计划） | 非 NULL，且由 `OpenDB` 执行 `UPDATE rate_limit_policies SET enabled=0 WHERE id=(SELECT rate_limit_policy_id FROM api_keys WHERE id=?)` 强制设为 `0` | `entB` |
| K3 | `false` | `OpenDB` 置 `quota_plan_id=NULL` | `OpenDB` 同句置 `rate_limit_policy_id=NULL` | `NULL`（创建不传 `entity_id`） |
| K4 | `false` | `false`（创建传非无限 `quota_plan`，外键保留非 NULL） | `OpenDB` 置 `rate_limit_policy_id=NULL` | `NULL`（创建不传 `entity_id`） |
| K5 | `false` | `OpenDB` 置 `quota_plan_id=NULL` | `OpenDB` 同句置 `rate_limit_policy_id=NULL` | `entA` |

所有 UPDATE 断言 `RowsAffected()==1`（K2 子查询 UPDATE 同样预期影响 1 行），随后用 `OpenDB` 一条 SELECT 回查 5 行的 `unlimited_quota`、`quota_plan_id`、`rate_limit_policy_id`、`entity_id` 确认前置状态与上表完全一致（测试内断言非空/为 NULL，验证 fixture 本身构造无误后再发 HTTP 请求，避免把 fixture 构造错当成接口缺陷）。K2 若因创建接口默认策略为 nil 导致 `rate_limit_policy_id` 为 NULL，则创建时显式传一条非空 `rate_limit_policy` 对象确保 `rate_limit_policy_id` 非 NULL（Phase 7 用返回对象的 `rate_limit_policy_id` 字段或 `OpenDB` 查询非空断言）。

##### 执行步骤

所有请求都带 `description=<descFrag5>&page_size=100`（只命中本组 5 个 Key，隔离外部数据），依次叠加：

1. `quota_plan_unlimited=true`。
2. `quota_plan_unlimited=false`。
3. 既有 `unlimited_quota=true`（对照参数区分）。
4. `rate_limit_policy_enabled=true` 与 `rate_limit_policy_enabled=false`。
5. `entity_name=<nameFragA>`（张三独特子串，此时不需要也不传 `entity_id`——未挂载 `entity_id=NULL` 的 K3 也会被搜到候选池但应被 `entity_name` 排除，正好验证 NULL Entity 行排除逻辑）。
6. 组合：`entity_name=<nameFragA>&quota_plan_unlimited=false&rate_limit_policy_enabled=false`。
7. 未命中：`entity_name=不存在实体名-<随机串>`。

##### 请求参数

上述各 Query map（统一 `description=<descFrag5>&page_size=100`，单页内全部返回）。

##### 预期返回结果

以下期望均为精确的 5 个 fixture ID 子集：每个请求均 **ErrNum=200**，且直接断言 `pagination.total == len(expectedIDs)`、`len(list) == len(expectedIDs)`、返回 `id` 集合与 `expectedIDs` `ElementsMatch`（不取交集、不用 `Contains`）：

- 步骤 1 `quota_plan_unlimited=true`：只命中 **K2**（K1 的 `unlimited_quota=true` 不能让它误入列表，证明未把该参数错映射成 `api_keys.unlimited_quota`）。
- 步骤 2 `quota_plan_unlimited=false`：命中 **{K1, K3, K4, K5}**（K3/K5 无配额计划行因显示「有限」也包含在内；K2 排除）。
- 步骤 3 既有 `unlimited_quota=true`：命中 **K1**（与步骤 1 结果不同，双向锁死参数差异）。
- 步骤 4：`rate_limit_policy_enabled=true` 只命中 **K1**；`false` 命中 **{K2, K3, K4, K5}**（含策略为 `enabled=false` 的 K2 和策略为 NULL 的 K3/K4/K5）。
- 步骤 5 `entity_name=<nameFragA>`：命中挂载 `entA` 的 **{K1, K5}**（不含未挂载 Entity 的 NULL 行）。
- 步骤 6 三条件 AND：`entity_name` 先限定到 `{K1,K5}`，再与 `quota_plan_unlimited=false`（`{K1,K3,K4,K5}`）和 `rate_limit_policy_enabled=false`（`{K2,K3,K4,K5}`）取交集 → 期望 **{K5}**（`total=1`，K1 因限流启用被排除）。
- 步骤 7 未命中：`total=0`，`list` 为长度 0 的数组（非 null、非对象，顶层结构仍是 `list+pagination`）。

---

#### 7.4.21 AK-2-020：服务端排序全表生效与跨页稳定性（#341）

##### 设计思路

直接针对 issue 标题中的「排序只作用于当前页」。构造**字典序最小的几条记录恰好位于默认顺序的最后一页（第 21~25 条）**的场景：如果服务端只在当前页 20 条内做本地排序，字典序最小的那批记录不会出现在第 1 页（或顺序与全表字典序不符）；只有 SQL 层 `ORDER BY ... LIMIT` 全表排序后分页才会把它们放到第 1 页。同时覆盖大量同值排序键下 `inner_id` 二级排序键保证跨页无重复/遗漏，以及 `create_time` 白名单可用。

##### 前提数据准备

独立 Entity `entSort`（同组清理），按固定创建顺序 `i=0..24` 创建 25 个 Key：
- 令 `rank(i)` 映射：`i=0..19`（先创建、默认排前 20）对应字典序标签 `t = 05..24`（`fmt.Sprintf("sortkey-%02d", i+5)`，升序自然排在后面）；
- `i=20..24`（后创建、默认排在第 2 页）对应字典序标签 `t = 00..04`（`fmt.Sprintf("sortkey-%02d", i-20)`，是**全表字典序最小的 5 个**）。
- `description` 设为对应 `"sortkey-XX"` 字符串；`enabled` 设为 `i < 20`（20 个 true、5 个 false）。

##### 执行步骤

1. 默认无排序基线：请求 `page=1&page_size=20` 记录这 20 个 ID（确认第 2 页的 5 个 `sortkey-00..04` ID 不在基线第 1 页）。
2. 请求 `sort_by=description&sort_order=asc&page=1&page_size=10` 以及 `page=2`、`page=3`。
3. 请求 `sort_by=description&sort_order=DESC`（大写合法）的 `page=1&page_size=10` 与 `page=3`。
4. 请求 `sort_by=enabled&sort_order=desc&page_size=8` 的 `page=1/2/3/4`（20 true + 5 false 跨 4 页，每页 8 条：8/8/8/1）。
5. 请求 `sort_by=create_time&sort_order=desc&page_size=10` 的 `page=1/2/3`。

##### 请求参数

上述各 Query map（均带 `entity_id=<entSort>`）。

##### 预期返回结果

- 全部 **ErrNum=200**，每页 `pagination.total=25`、`page`/`page_size` 回显与请求一致。
- 步骤 1：基线第 1 页不含标签 `sortkey-00` 对应的 Key（前置确认字典序最小项默认确实不在第一页）。
- 步骤 2：
  - 第 1 页（`page=1, len=10`）包含的标签为 `sortkey-00` ~ `sortkey-09` 对应的 **10 个 Key ID**（精确 `ElementsMatch`）——**证明字典序最小、原本在第 2 页的记录被全表排序提到了第 1 页**；
  - 3 页返回 ID 两两不重复，合并 25 个 ID 与全部 fixture ID `ElementsMatch`；每页内部按标签字典序非降序（逐对比较 `list[j].description <= list[j+1].description`），且第 1 页最大标签 ≤ 第 2 页最小标签、第 2 页最大标签 ≤ 第 3 页最小标签（跨页有序）。
- 步骤 3：`sort_order=DESC` 第 1 页为字典序最大的 10 个标签（`sortkey-15`~`sortkey-24`）对应 ID 集合；第 1 页与第 3 页按标签非升序排列。
- 步骤 4：`enabled=desc`（true 排前 false 排后）：4 页 `len` 依次 **8、8、8、1**，前 3 页全部元素 `enabled==true`（共 20 个 true 恰好填满前 2.5 页：第 1、2 页及第 3 页前 4 个为 true、后 4 个为 false——因此精确断言合并序列**前 20 个元素全部 `enabled==true`、后 5 个全部 `enabled==false`**，且 25 个 ID 两两不重复并与全集 `ElementsMatch`，锁死同值跨页不重不漏）。
- 步骤 5：`create_time` 排序 3 页 ID 无重复、合并与 25 个全集 `ElementsMatch`（同秒创建的同值行由 `inner_id` 二级键保证稳定，不对同秒相对顺序做脆弱断言）。

---

#### 7.4.22 AK-2-021：独立实例重启时自动回填存量 `key_suffix`（迁移回填端到端，#341）

##### 设计思路

单测已覆盖 `BackfillAPIKeySuffix` 逻辑，本用例验证**真实服务进程在 `main()` 启动钩子中自动执行回填**（不靠人工调用接口），且回填完成后对外 HTTP 立即能按尾号搜到。利用 `StartServerWithSharedInfra(sharedRedis, sharedDBPath)` 显式共享 SQLite DB 文件路径的既有能力（`secret_at_rest` 已验证该模式）：显式传非空 `dbPath` 时 `sm.sharedDB=true`，`Shutdown()` 只停子进程、**不删除 DB 文件**，传入的 `sharedRedis` 因 `sharedRedis=true` 也不会被 `Shutdown` 关闭，可在停服后用 SQL 直接把存量行 `key_suffix` 清成 `''`（模拟先执行了只加列 DDL 的升级前状态），再起第二个实例触发启动回填。本用例为共享 SQLite 文件专属能力，与 `secret_at_rest` 一致在非 SQLite 默认后端形态下显式走该共享文件路径（传了非空 `sharedDBPath` 时框架固定使用 SQLite 文件，无需跳过）。

##### 前提数据准备

1. 启动内置 miniredis：`mr := miniredis.NewMiniRedis(); require.NoError(t, mr.Start())`；SQLite 文件路径 `dbPath := filepath.Join(t.TempDir(), "suffix_reboot.db")`。
2. **先初始化 DB 文件再启动**：`StartServerWithSharedInfra` 传入非空 `sharedDBPath` 时会跳过框架建表逻辑，故先调 `testutil.InitTestDB(dbPath, ddlPath)`（`db_ddl_sqlite.sql` 路径用五级 `..` 定位，实现已校验 `FileExists`）与 `testutil.SeedTestData(dbPath)`。随后 `sm1, err := testutil.StartServerWithSharedInfra(mr, dbPath)` 启动实例 S1（记录旧全局 `BaseURL`，`t.Cleanup` 中 `testutil.SetServerURL(oldBaseURL)` 恢复全局 client 指向，避免影响同包其他测试）。
3. 用 `BaseURL` 指向 S1 的局部 client 创建 4 个已知尾 4 的 Key，尾 4 分别为 `"aa01"`、`"bb02"`、`"cc03"`、`"dd04"`。
4. 用 `testutil.OpenDB(t, sm1)` 直查确认创建时 4 行的 `key_suffix` 已等于各自尾 4；随后执行 `UPDATE api_keys SET key_suffix = '' WHERE id IN (?, ?, ?, ?)` 清空这 4 行（模拟历史存量行），查询确认 `COUNT(*) WHERE key_suffix=''` 为 4；记录 4 行的 `created_at` 原始文本值；关闭游标与 `db` 句柄。
5. 调用 `sm1.Shutdown()` 停止 S1 进程，确认 S1 端口已退出（由 `Shutdown` 内 `cmd.Wait()` 保证进程已退出）。

##### 执行步骤

1. `sm2, err := testutil.StartServerWithSharedInfra(mr, dbPath)` 启动实例 S2（同一个 DB 文件与 `mr`），要求启动成功（证明启动回填正常完成、未因空值或锁超时拒启动）；`t.Cleanup` 调 `sm2.Shutdown()`（若未失败已启动）、`testutil.CleanupTestDB(dbPath)` 清理临时 SQLite 文件及 `-wal/-shm`、关闭 `mr`（注意用单点 cleanup 防重复关闭报错，`miniredis.Close`/`sql.DB.Close` 可安全重复调用）。
2. 用指向 `sm2.ServerURL` 的新局部 client 分别请求 `?key_suffix=aa01`、`?key_suffix=bb02`、`?key_suffix=cc03`、`?key_suffix=dd04`。
3. 用新的 `testutil.OpenDB(t, sm2)` 直查这 4 行的 `key_suffix` 与 `created_at`。
4. 再连续请求一次列表接口 `?key_suffix=aa01`，直查该行的 `updated_at` 两次读取间隔无写变化（证明查询操作本身不再触发回填 UPDATE）。

##### 请求参数

S1/S2 各自 URL 下的 `GET /open-api/v1/api-keys` Query `{"key_suffix":"aa01"}` 等（不传 `page`，用默认分页）。

##### 预期返回结果

- 两个实例 `StartServerWithSharedInfra` 均成功返回（启动前回填在 HTTP 监听前同步完成）。
- 步骤 2：四个请求均 **ErrNum=200**，每个 `total=1, len(list)=1`，返回元素的 `key` 与 S1 创建时对应的那把 Key 明文一致（回填没有把密文尾 4 写进去），响应元素不含 `key_suffix` 键。
- 步骤 3（DB 直查）：4 行的 `key_suffix` 已全部被启动回填更新为 `"aa01"`/`"bb02"`/`"cc03"`/`"dd04"`，且 4 行的 `created_at` 与清空列前记录的原始时间戳**完全一致**（回填不改创建时间，也不改 `api_key` 密文——一并比对 `api_key` 列值在重启前后逐字节相等）。
- 步骤 4：纯查询后 `key_suffix` 不变、行内容不变（回填只在启动时执行一次，不在读路径反复刷行）。

---

#### 7.4.23 AK-2-022：加密态存储下 Key/尾号检索与筛选 SQL 常数级锁（#341）

##### 设计思路

验证开启 DB 落盘加密（`keyring`）后：① `api_key` 列存的是 `enc$v1$` 密文（直接 SQL `RIGHT/LIKE` 根本搜不到明文尾号），而 `key` 精确哈希与 `key_suffix` 列检索在密文环境下照常工作；② 新关联筛选（预查窄 ID + `COALESCE`/`IN` 主查询）的 SQL 查询次数保持**常数级**，不随 `page_size` 或结果条数变化。遵循 #337 原则**不写墙钟耗时阈值**，用监控端口 Prometheus `sql_access` 计数器增量（参考 `perf_count_test.go` 已验证的解析方法）断言精确 SQL 条数。

##### 前提数据准备

1. 在 `t.TempDir()` 生成 keyring 文件（复用 `secret_at_rest` 的格式：32 字节随机主密钥，`ActiveKeyID = 1\n[Keys]\n  1 = "<base64>"\n`），`extraTOML := fmt.Sprintf("[Security]\nMasterKeyFile = \"%s\"\n", filepath.ToSlash(keyFile))`（`filepath.ToSlash` 防 Windows 反斜杠转义问题）。
2. 通过 `testutil.StartServerWithMonitorAuto(extraTOML)` 启动带监控端口的独立实例 `smEnc`（若启动修改了全局 client `BaseURL`，`t.Cleanup` 恢复为旧 `BaseURL`；所有 HTTP 请求用独立 `Client` 实例，`BaseURL` 指向 `smEnc.ServerURL`）；`t.Cleanup` 调 `smEnc.Shutdown()`。
3. 在 `smEnc` 创建 25 个 Key，分两种关联形态混合（让 `rate_limit_policy_enabled=false` 同时命中部分启用/部分未启用行）：
   - 前 10 个：自定义完整 Key（尾 4 各不相同如 `"k01a"`...`"k10a"`，另让其中 2 个同尾 4 `"dup1"` 验证加密下同尾多命中）+ `rate_limit_policy` 显式 `enabled=true`（含一条 TPM 规则）；
   - 后 15 个：自定义完整 Key + 省略 `rate_limit_policy`（或用 `OpenDB` 将 `rate_limit_policy_id` 置 NULL）→ 预期 `rate_limit_policy_enabled=true` 命中 10 个、`false` 命中 15 个（先用一次列表请求记录实际命中的 ID 集合作为后续 SQL 计数窗口的数据，SQL 计数断言不依赖命中条数）。

##### 执行步骤

1. 用 `testutil.OpenDB(t, smEnc)` 直查前 3 把 Key 的 `api_key` 与 `key_suffix` 列值：断言 `api_key` 以 `"enc$v1$"` 开头且不包含明文子串，而 `key_suffix` 等于各自明文尾 4。
2. 在加密实例上请求 `?key=<完整明文>`、`?key=<Key中间4位>`、`?key_suffix=<同尾4>`（同尾那组）。
3. 请求 `rate_limit_policy_enabled=true` 的 `page=1&page_size=20` 验证列表内容过滤正确（返回 ID 集合与期望 10 个 `ElementsMatch`、`total=10`）；请求 `rate_limit_policy_enabled=false` 验证返回 15 个（`total=15`）。
4. 预热 1 次 `rate_limit_policy_enabled=false&page_size=20` 请求。抓取 `http://<smEnc.MonitorURL>/monitor/metrics`（监控 URL 取法与 `perf_count_test.go` 一致）统计基线，连续发送 K=5 次 `?rate_limit_policy_enabled=false&page_size=20`，再抓指标算增量；对 `page_size=1` 重复 5 次测量增量。
5. 对 `entity_name` 或 `quota_plan_unlimited=true`（如选用 `entity_name` 需建 Entity；为简洁直接对 `quota_plan_unlimited=true` 再测一组 5 次 `page_size=20`）统计预查 SQL 增量。

##### 请求参数

如上各 Query map（针对 `smEnc.ServerURL`）。

##### 预期返回结果

- 步骤 1：3 行 `api_key` 均为 `enc$v1$` 密文且不含明文首尾片段；`key_suffix` 分别为对应明文尾 4。
- 步骤 2：完整 `key` 精确查询命中 1 条（`total=1`，且返回 `key` 明文等于查询输入，证明库中解密正常）；片段查询 `total=0`；同尾 `key_suffix` 查询 `total` 等于实际构造的同尾条数（如为构造 2 个同尾则 `total=2`，两元素 ID 匹配，明文均正确解密返回）。
- 步骤 3：`rate_limit_policy_enabled=true` 命中 10 个、`false` 命中 15 个，均 `total` 与 ID 集合精确匹配，元素 `rate_limit_policy.enabled` 与条件一致（对 `false` 中未挂载策略的元素 `rate_limit_policy.enabled` 为默认 false 或 nil，均按页面「未启用」口径处理，不断言 nil 字段非 nil——只断言非空时 `enabled==false` 或未设置时 `policy` 对象为默认占位）。
- 步骤 4（`rate_limit_policy_enabled=false`，5 次请求增量，**两组 `page_size=20` 与 `page_size=1` 增量完全相同**）：
  - `api_keys` 非 `count(*)` 的列表 SELECT 增量 = **5**（每次请求恰好 1 条分页 SELECT，无全量重查）；
  - `api_keys` 的 `count(*)` 增量 = **5**；
  - `rate_limit_policies` **预查 SELECT**（`FROM rate_limit_policies` 且**不含 `in(`**）增量 = **10**（列表查询与 `COUNT(*)` 各自需要同一过滤条件，故每次 HTTP 请求列表与 COUNT 各跑 1 次窄 ID 预查，共固定 2 次/请求，与页大小无关）；
  - `rate_limit_policies` 关联批量预加载 SELECT（`FROM rate_limit_policies` 且含 `in(`）增量 **≤ 5**（页内有关联对象的批量 `IN` 最多每页 1 次；若 `page_size=1` 时命中的恰好是 NULL 外键行则该页不发 `IN`，故不断言死 `=5`，预查本身则精确 `=10`）。其余无关关联表 SQL 不超出既有 `populateAssociatedDataBatch` 批量口径（均为常数级 `IN`）。
- 同时断言 `page_size=20` 与 `page_size=1` 两组的预查 SQL 增量完全相等（均为 10）。
- 步骤 5（`quota_plan_unlimited=true` 5 次请求增量）：`quota_plans` 预查 SELECT（`FROM quota_plans` 且不含 `in(`）增量精确 = **10**，主分页 SELECT 与 COUNT 增量各 = **5**。
- 全程零墙钟耗时阈值断言。

---

#### 7.4.24 本组新增用例的数据隔离、清理约定与集成测试 skill 自检记录

**数据隔离与实现约束**：

1. `AK-2-014`~`AK-2-020`（7 个用例）统一放在一个**新的独立测试函数**（如 `TestAPIKeyListServerFilter`）中按固定顺序执行（**不调用 `t.Parallel()`**），跑在包级 `TestMain` 共享实例 `sm` 上，**不修改 `TestAPIKey_List` 的既有 fixture 和子测试顺序**，因此不会破坏 `AK-2-004/AK-2-007` 基线 `total=2` 的断言。
2. `AK-2-014`~`AK-2-020` 各自创建独立的 Entity-Type（或共享本测试函数内 1 个 Entity-Type、各自独立 Entity）与独立 Entity，全部列表请求显式带 `entity_id` 隔离；用函数/用例级 `t.Cleanup` 按「先删 API-Key（`DELETE /open-api/v1/api-keys/{id}`）→ `testutil.DeleteEntity` → `testutil.DeleteEntityType`（只读用户先 `DELETE /open-api/v1/auth/users/{name}`）」顺序彻底清理，返回后不影响同包后续测试函数。
3. 测试 helper `testutil.CreateEntityType` / `CreateEntity` / `DeleteEntity` 操作全局 `GetClient()`：在共享实例用例中调用它们时确保全局 `BaseURL` 指向 `sm`（进入测试函数时保存并在 cleanup 恢复）。只读 Session 凭证与独立实例请求**一律使用拷贝 `Client` 结构体的局部 client**（`cli := *testutil.GetClient(); cli.BaseURL = ...; cli.Headers = map[string]string{...}`），禁止用 `testutil.SetHeader` 修改全局 Header 后忘记清理。
4. 所有集合一致性断言用 `assert.ElementsMatch`（禁止用 `Contains` 检查子集代表全集）；分页排序断言用明确的相邻元素顺序比较或精确期望序列；性能 SQL 计数断言用监控端口指标增量（或 `OpenDB` 结果），不写墙钟耗时上限。422 响应断言 `resp.ErrNum == 422`（以及 `APIResponse` 自带 HTTP Status 字段若存在则一致），并检查响应不是 500。所有带自定义明文 `key` 的导入请求使用 run-scoped 唯一字符串（含 `testutil.UniqueName` 或纳秒随机串），仅使用合法字符集（字母数字 `-` `_`，长度 ≤128，符合创建合同）。
5. InnerAPI 导出本次无变更（`key_suffix` 不进入导出），无需更新 `test/integration/tests/innerapi/` 下 `design.md`。
6. **SQLite 测试环境写锁 flake 处理（仅 fixture 写路径，绝不重试查询断言）**：SQLite 单写者模型下后台审计刷盘/请求写事务偶发 `SQLITE_BUSY`（0ms 返回 `database is locked`），造成 fixture 的 POST/PATCH/DELETE 偶发 `Database Exception 500`（仓库 #233 等已有记录）。测试中：
   - 测试直接 `OpenDB` 做种子 SQL 修改/读取后**立即 `db.Close()` 再发 HTTP 写请求**，避免测试直连连接自身持锁参与竞争；
   - fixture 写辅助函数（`sfPostOK` / `sfWriteRetry` 仅包裹 POST 创建、PATCH 幂等改描述与清理 DELETE）对 `ErrNum=500` 做最多 8 次、100ms 间隔的有限退避重试；**所有列表 GET 断言与 422 负向断言绝不重试**，过滤/排序/`total`/字段断言严格按第一次响应判定。

**`ai-gateway-api-integration-test-design` skill 12 项清单自检**：

| # | 检查项 | 本批用例落实 / 不适用说明 |
|---|--------|--------------------------|
| 1 | PATCH/PUT 省略字段保留原值 | 本次写路径在 `newAPIKeyDataToParam` 新增了 `KeySuffix` 赋值，已针对性在 `AK-2-016` 加「PATCH 只传 `description` → 原 `key_suffix` 仍能搜到且详情 `key` 不变」断言；未提交字段省略语义由既有 AK-5 回归覆盖（Phase 9 执行） |
| 2 | PUT/PATCH 对称性 | 本次未改 PUT/PATCH 接口字段或校验，无新对称分支；Phase 9 跑 `full_update`/`partial_update` 回归 |
| 3 | 4xx 回读零变更 | `AK-2-018` 每个 422 后立即回读基线列表，断言 `total`、ID 集合（`ElementsMatch`）及元素 `description`/`enabled`/`key`/`update_time` 逐项不变，含注入串 422 |
| 4 | 非法值/边界值矩阵 + 归因 + 防泄漏 | `AK-2-018` 覆盖 `max` 通过 / `max+1` 拒绝、多字节按字节边界（512/513 字节中文）、`key_suffix` 4 字节与空白字符、互斥、`sort_by` 全白名单外典型值与注入串、`sort_order` 依赖缺失；均断言 422 与字段归因，额外断言超长 `key` 的 `ErrMsg` 不含输入 Key 明文片段 |
| 5 | 跨对象引用存在性与完整性 | 本次未改外键存在性写校验；`entity_name` 按真实挂载 Entity 过滤在 `AK-2-019` 覆盖（含 NULL 挂载行排除），Entity 删除挂载检查由既有 `tests/entity/delete` 在 Phase 9 回归 |
| 6 | 更新副作用与运行时状态连续性 | 无写业务逻辑变更；`AK-2-021` 断言回填前后 `created_at` 与 `api_key` 密文值逐字节不变（配额/限流配置亦不改写） |
| 7 | 审计/操作日志断言 | 本次仅只读查询接口新增筛选/排序参数，无写审计新路径；`AK-2-018` 已断言 4xx 错误消息不携带敏感 Key 明文（对应家族 7 的脱敏关注点） |
| 8 | InnerAPI 导出/编译产物断言 | `key_suffix` 明确不进入 InnerAPI 导出，响应 JSON 字段契约未新增字段；Phase 9 跑 `./tests/innerapi/mod_api_key/...` 回归，Phase 8 跑 schema 全量确认导出 Schema 不变 |
| 9 | 数值精度与口径 | 无价格/金额字段改动；`total` 整型口径与 `list` 跨页并集一致性在 `AK-2-014/015/016` 做回归锁 |
| 10 | 并发用例（MySQL build tag） | 本次非并发写事务缺陷，无需新增并发修复用例；既有 `//go:build mysql` 的 `TestAPIKey_CreateConcurrentMySQL` 在 Phase 9 有 MySQL 环境时执行，验证写路径新增 `key_suffix` 列在并发 INSERT 下无锁冲突/报错 |
| 11 | 查询/过滤参数矩阵 + 返回形状 | `AK-2-014`~`016`、`AK-2-019` 做组合矩阵；空命中显式断言顶层仍为 `{list: [], pagination: {...}}`（`list` 为 slice 非对象），未命中 `total=0`；数据隔离统一 `entity_id` 或 `intersect` 过滤避免跨 fixture 干扰 |
| 12 | 合同一致性核对 | 全部断言以修订后的 `api-keys.md` §2.2 为唯一依据。已在设计中显式记录两处**合同相对 issue 原文的变更**：不提供 `keyword`（用列级参数替代）与本次不改前端 `client-filter`，因此测试不固化了「必须有 `keyword`」或「前端已全表搜」的错误预期 |

**10 条反面模式核对结论**：无只测正路径（`AK-2-018` 26+ 负向矩阵）；无只断言 4xx 不回读（每次 422 后都回读）；无 PATCH 只断言被改字段（`AK-2-016` 断言未提交的 `key` 与检索能力保留）；无集合用 `Contains` 替代精确匹配（全部 ID 集合 `ElementsMatch`）；无按实现现状写断言（期望集合均由 fixture 属性独立计算）；审计/脱敏/导出/并发/相邻接口回归已按上表归入 Phase 8/9 回归执行；无「并发以后再说」导致本变更写路径并发裸奔（用既有 mysql build-tag 用例回归）。

---

### 8.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | API-Key |
| 接口名称 | 查询单个 API-Key |
| 方法 | GET |
| 路径 | `/open-api/v1/api-keys/{id}` |
| 说明 | 详情，quota_plan 含 balance |

### 8.2 接口参数说明

#### 8.2.1 请求参数

##### URI 参数

| 参数名 | 类型 | 必填 | 说明 |
|--------|------|------|------|
| id | string | Y | API-Key 标识 |

#### 8.2.2 返回数据字段

同 6.2.2，`quota_plan` 包含 `balance`。

### 8.3 测试场景总览

| 编号 | 场景 | 测试类型 | 简要说明 |
|------|------|---------|---------|
| AK-3-001 | 详情返回包含 balance | 正常参数 | quota_plan.balance 存在 |
| AK-3-002 | 查询不存在的 API-Key | 异常参数 | 验证 ErrNum=404 |

### 8.4 测试场景详细设计

#### 8.4.1 AK-3-001：详情返回包含 balance（正常参数）

##### 设计思路

验证详情接口返回中 `quota_plan.balance` 存在且为对象。

##### 前提数据准备

已创建非无限配额 API-Key。

##### 执行步骤

1. 发送 GET 请求到 `/open-api/v1/api-keys/{id}`。
2. 验证返回 `quota_plan.balance`。

##### 请求参数

URI：`id`

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| id | 非空字符串 | NotEmpty |
| quota_plan | 非空对象 | IsObject |
| quota_plan.balance | 非空对象 | IsObject |
| quota_plan.balance.used | 大于等于 0 | Gte(0) |
| quota_plan.balance.remaining | 大于等于 0 | Gte(0) |

---

#### 8.4.2 AK-3-002：查询不存在的 API-Key（异常参数）

##### 设计思路

验证查询不存在的 ID 时返回 404。

##### 前提数据准备

无

##### 执行步骤

1. 发送 GET 请求到 `/open-api/v1/api-keys/non-existent-id`。
2. 验证返回错误码。

##### 请求参数

URI：`non-existent-id`

##### 预期返回结果

**ErrNum**：404  
**ErrMsg**：API-Key 不存在的错误信息  
**Data**：null

---

## 9. 全量更新 API-Key

### 9.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | API-Key |
| 接口名称 | 全量更新 API-Key |
| 方法 | PUT |
| 路径 | `/open-api/v1/api-keys/{id}` |
| 说明 | 全量替换，`key` 字段忽略 |

### 9.2 接口参数说明

#### 9.2.1 请求参数

##### URI 参数

| 参数名 | 类型 | 必填 | 说明 |
|--------|------|------|------|
| id | string | Y | API-Key 标识 |

##### Body 参数

同创建接口。

#### 9.2.2 返回数据字段

同创建接口。

### 9.3 测试场景总览

| 编号 | 场景 | 测试类型 | 简要说明 |
|------|------|---------|---------|
| AK-4-001 | 全量更新 quota_plan 触发余额重置 | 正常参数 | 验证级联更新 |
| AK-4-002 | 全量更新传入 key 被忽略 | 业务规则 | key 保持不变 |
| AK-4-003 | 全量更新后查询一致性 | 返回数据 | PUT 后立即 GET，验证数据一致 |
| AK-4-004 | 全量更新非法 quota_plan unit | 合法性条件 | 验证 ErrNum=422 |

### 9.4 测试场景详细设计

#### 9.4.1 AK-4-001：全量更新 quota_plan 触发余额重置（正常参数）

##### 设计思路

验证全量更新 `quota_plan.quota` 为新值时，余额同步重置。

##### 前提数据准备

已创建 API-Key。

##### 执行步骤

1. 发送 PUT 请求到 `/open-api/v1/api-keys/{id}`，传入完整 Body，`quota_plan.quota` 改为新值。
2. 验证返回 `quota_plan.quota` 为新值，查询余额 `remaining` 同步更新。

##### 请求参数

```json
{
    "description": "test-key-updated",
    "quota_plan": {
        "unlimited": false,
        "quota": 500000,
        "unit": "total_token",
        "reset_period": "monthly"
    },
    "rate_limit_policy": {
        "enabled": false,
        "rules": {}
    },
    "route_rules": {
        "enabled": false,
        "rules": []
    }
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| description | "test-key-updated" | Equals |
| quota_plan.quota | 500000 | Equals |
| quota_plan.balance | 不存在 | NotExists |

---

#### 9.4.2 AK-4-002：全量更新传入 key 被忽略（业务规则）

##### 设计思路

验证更新接口传入 `key` 不生效，应保持原值不变。

##### 前提数据准备

已创建 API-Key，记录原 key 值。

##### 执行步骤

1. 发送 PUT 请求，完整 Body 含 `key`: "new-key"。
2. 验证返回 `Data.key` 保持原值不变。

##### 请求参数

```json
{
    "key": "new-key",
    "description": "test-key-ignore-key",
    "quota_plan": {
        "unlimited": true
    },
    "rate_limit_policy": {
        "enabled": false,
        "rules": {}
    },
    "route_rules": {
        "enabled": false,
        "rules": []
    }
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| key | 与原 key 一致 | Equals |
| description | "test-key-ignore-key" | Equals |

---

#### 9.4.3 AK-4-003：全量更新后查询一致性（返回数据）

##### 设计思路

验证 PUT 更新成功后，立即通过 GET 查询，返回数据与更新请求一致。

##### 前提数据准备

已创建 API-Key。

##### 执行步骤

1. 发送 PUT 请求更新 API-Key。
2. 发送 GET 请求查询该 API-Key。
3. 对比两次返回的数据是否一致（忽略 balance）。

##### 请求参数

```json
{
    "description": "test-key-consistency",
    "enabled": false,
    "quota_plan": {
        "unlimited": true
    },
    "rate_limit_policy": {
        "enabled": false,
        "rules": {}
    },
    "route_rules": {
        "enabled": false,
        "rules": []
    }
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| description | "test-key-consistency" | Equals |
| enabled | false | Equals |

---

#### 9.4.4 AK-4-004：全量更新非法 quota_plan unit（合法性条件）

##### 设计思路

验证全量更新时 `quota_plan.unit` 仅支持 `total_token`。

##### 前提数据准备

已创建 API-Key。

##### 执行步骤

1. 发送 PUT 请求，`quota_plan.unit` 为非法值。
2. 验证返回错误码。

##### 请求参数

```json
{
    "description": "test-key-bad-unit-update",
    "quota_plan": {
        "unlimited": false,
        "quota": 100,
        "unit": "invalid_unit"
    },
    "rate_limit_policy": {
        "enabled": false,
        "rules": {}
    },
    "route_rules": {
        "enabled": false,
        "rules": []
    }
}
```

##### 预期返回结果

**ErrNum**：422  
**ErrMsg**：包含 unit 非法的错误信息  
**Data**：null

---

#### 9.4.5 AK-4-005：全量更新 quota_plan 切换为 RMB（正常参数）

##### 设计思路

验证全量更新可将 `quota_plan.unit` 从 `total_token` 切换为 `RMB`，并同步按新的 RMB 配额重置余额。

##### 前提数据准备

已创建 `unit=total_token` 的 API-Key。

##### 执行步骤

1. 发送 PUT 请求，`quota_plan.unit=RMB`、`quota=999.99`。
2. 验证返回 `quota_plan.unit=RMB`、`quota=999.99`。
3. 调用 quota-plan 接口，验证 `balance.remaining=999.99`、`balance.used=0`。

##### 请求参数

```json
{
    "description": "test-key-rmb-update",
    "quota_plan": {
        "unlimited": false,
        "quota": 999.99,
        "unit": "RMB",
        "reset_period": "monthly"
    },
    "rate_limit_policy": {
        "enabled": false,
        "rules": {}
    },
    "route_rules": {
        "enabled": false,
        "rules": []
    }
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| quota_plan.unit | "RMB" | Equals |
| quota_plan.quota | 999.99 | Equals |
| quota_plan.balance | 不存在 | NotExists |

---

## 10. 部分更新 API-Key

### 10.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | API-Key |
| 接口名称 | 部分更新 API-Key |
| 方法 | PATCH |
| 路径 | `/open-api/v1/api-keys/{id}` |
| 说明 | 部分更新，`key` 字段忽略 |

### 10.2 接口参数说明

#### 10.2.1 请求参数

##### URI 参数

| 参数名 | 类型 | 必填 | 说明 |
|--------|------|------|------|
| id | string | Y | API-Key 标识 |

##### Body 参数

同创建接口，仅传需修改字段。

#### 10.2.2 返回数据字段

同创建接口。

### 10.3 测试场景总览

| 编号 | 场景 | 测试类型 | 简要说明 |
|------|------|---------|---------|
| AK-5-001 | 部分更新 enabled | 正常参数 | enabled 更新，其余不变 |
| AK-5-002 | 部分更新 route_rules | 正常参数 | route_rules 更新 |
| AK-5-003 | 部分更新后查询一致性 | 返回数据 | PATCH 后立即 GET，验证数据一致 |
| AK-5-004 | 部分更新非法 rate_limit_policy | 合法性条件 | 验证 ErrNum=422 |
| AK-5-005 | 部分更新 quota_plan 切换为 RMB | 正常参数 | unit 切换后余额同步重置 |
| AK-5-006 | 部分更新省略 models/subnet 保持原值 | 契约钉死 | PATCH 省略 models/subnet 时白名单不被重置为 ["*"]（issue #151 回归） |
| AK-5-007 | 部分更新显式修改 models/subnet 生效 | 正常参数 | 显式提供的 models/subnet 正确更新 |

### 10.4 测试场景详细设计

#### 10.4.1 AK-5-001：部分更新 enabled（正常参数）

##### 设计思路

验证部分更新 `enabled` 成功，其余字段保持不变。

##### 前提数据准备

已创建 API-Key。

##### 执行步骤

1. 发送 PATCH 请求到 `/open-api/v1/api-keys/{id}`。
2. 验证返回 `Data.enabled=false`。

##### 请求参数

```json
{
    "enabled": false
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| enabled | false | Equals |
| description | 与原值一致 | Equals |

---

#### 10.4.2 AK-5-002：部分更新 route_rules（正常参数）

##### 设计思路

验证部分更新 `route_rules` 成功。

##### 前提数据准备

已创建 API-Key。

##### 执行步骤

1. 发送 PATCH 请求，传入新的 `route_rules`。
2. 验证返回 `route_rules` 与输入一致。

##### 请求参数

```json
{
    "route_rules": {
        "enabled": true,
        "rules": [
            {
                "name": "default",
                "Cond": "default_t()",
                "targets": [
                    {
                        "ClusterName": "cluster1",
                        "Weight": 100
                    }
                ]
            }
        ]
    }
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| route_rules.enabled | true | Equals |
| route_rules.rules[0].name | "default" | Equals |
| route_rules.rules[0].targets[0].ClusterName | "cluster1" | Equals |

---

#### 10.4.3 AK-5-003：部分更新后查询一致性（返回数据）

##### 设计思路

验证 PATCH 更新成功后，立即通过 GET 查询，返回数据与更新请求一致。

##### 前提数据准备

已创建 API-Key。

##### 执行步骤

1. 发送 PATCH 请求更新 `models`。
2. 发送 GET 请求查询该 API-Key。
3. 对比两次返回的 `models`。

##### 请求参数

```json
{
    "models": ["gpt-3.5-turbo"]
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| models | ["gpt-3.5-turbo"] | Equals |

---

#### 10.4.4 AK-5-004：部分更新非法 rate_limit_policy（合法性条件）

##### 设计思路

验证部分更新 `rate_limit_policy` 时同样受 RateLimitPolicy 合法性条件约束。

##### 前提数据准备

已创建 API-Key。

##### 执行步骤

1. 发送 PATCH 请求，`rate_limit_policy.rules.tpm[].window_minutes=0`。
2. 验证返回错误码。

##### 请求参数

```json
{
    "rate_limit_policy": {
        "enabled": true,
        "rules": {
            "tpm": [
                {"name": "t1", "model": "*", "window_minutes": 0, "max_tokens": 100, "step_minutes": 1}
            ]
        }
    }
}
```

##### 预期返回结果

**ErrNum**：422  
**ErrMsg**：包含 window_minutes 非法的错误信息  
**Data**：null

---

#### 10.4.5 AK-5-005：部分更新 quota_plan 切换为 RMB（正常参数）

##### 设计思路

验证 PATCH 可单独修改 `quota_plan.unit` 与 `quota`，切换为金额型配额后余额同步重置。

##### 前提数据准备

已创建 `unit=total_token` 的 API-Key。

##### 执行步骤

1. 发送 PATCH 请求，`quota_plan.unit=RMB`、`quota=888.88`。
2. 验证返回 `quota_plan.unit=RMB`、`quota=888.88`。
3. 调用 quota-plan 接口，验证 `balance.remaining=888.88`、`balance.used=0`。

##### 请求参数

```json
{
    "quota_plan": {
        "unlimited": false,
        "quota": 888.88,
        "unit": "RMB",
        "reset_period": "weekly"
    }
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| quota_plan.unit | "RMB" | Equals |
| quota_plan.quota | 888.88 | Equals |
| quota_plan.balance | 不存在 | NotExists |

---

#### 10.4.6 AK-5-006：部分更新省略 models/subnet 保持原值（契约钉死）

##### 设计思路

钉死 PATCH"仅传需修改字段"契约对 `models`/`subnet` 的适用（api-keys.md §2.5，issue #151）：PATCH 省略两字段时必须保留原值，不得被静默重置为默认 `["*"]`（修复前 storager 层默认值回填会绕过 DAO nil-skip，属数据丢失 + 权限放大）。

##### 前提数据准备

已创建 API-Key，显式指定 `models=["controlled-model-a"]`、`subnet=["10.0.0.0/24"]`。

##### 执行步骤

1. POST 创建携带白名单的 API-Key。
2. PATCH 仅修改 `description`，省略 `models`/`subnet`。
3. GET 查询，验证 `description` 已更新，`models`/`subnet` 保持创建时的白名单原值。

##### 预期返回结果

**ErrNum**：200  
**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| models | ["controlled-model-a"] | Equals |
| subnet | ["10.0.0.0/24"] | Equals |

---

#### 10.4.7 AK-5-007：部分更新显式修改 models/subnet 生效（正常参数）

##### 设计思路

验证 PATCH 显式提供 `models`/`subnet` 时正常更新（与 AK-5-006 互补，防止过度修复导致显式更新失效）。

##### 前提数据准备

已创建 API-Key，指定 `models=["controlled-model-a"]`。

##### 执行步骤

1. PATCH 显式传入新的 `models=["model-x","model-y"]`、`subnet=["192.168.0.0/16"]`。
2. GET 查询，验证两字段已更新为新值。

##### 预期返回结果

**ErrNum**：200  
**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| models | ["model-x", "model-y"] | Equals |
| subnet | ["192.168.0.0/16"] | Equals |

---

## 11. 删除 API-Key

### 11.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | API-Key |
| 接口名称 | 删除 API-Key |
| 方法 | DELETE |
| 路径 | `/open-api/v1/api-keys/{id}` |
| 说明 | 级联删除专属资源 |

### 11.2 接口参数说明

#### 11.2.1 请求参数

##### URI 参数

| 参数名 | 类型 | 必填 | 说明 |
|--------|------|------|------|
| id | string | Y | API-Key 标识 |

#### 11.2.2 返回数据字段

Data 为 null。

### 11.3 测试场景总览

| 编号 | 场景 | 测试类型 | 简要说明 |
|------|------|---------|---------|
| AK-6-001 | 删除 API-Key | 正常参数 | 级联清理，再次查询返回 404 |
| AK-6-002 | 删除不存在的 API-Key | 异常参数 | 验证 ErrNum=404 |

### 11.4 测试场景详细设计

#### 11.4.1 AK-6-001：删除 API-Key（正常参数）

##### 设计思路

验证删除 API-Key 成功，并级联清理专属资源。

##### 前提数据准备

已创建 API-Key。

##### 执行步骤

1. 发送 DELETE 请求到 `/open-api/v1/api-keys/{id}`。
2. 验证返回成功。
3. 再次查询，验证返回 404。

##### 请求参数

URI：`id`

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| Data | null | IsNull |

---

#### 11.4.2 AK-6-002：删除不存在的 API-Key（异常参数）

##### 设计思路

验证删除不存在的 API-Key 时返回 404。

##### 前提数据准备

无

##### 执行步骤

1. 发送 DELETE 请求到 `/open-api/v1/api-keys/non-existent-id`。
2. 验证返回错误码。

##### 请求参数

URI：`non-existent-id`

##### 预期返回结果

**ErrNum**：404  
**ErrMsg**：API-Key 不存在的错误信息  
**Data**：null

---

## 12. 查询配额计划

### 12.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | API-Key |
| 接口名称 | 查询配额计划 |
| 方法 | GET |
| 路径 | `/open-api/v1/api-keys/{id}/quota-plan` |
| 说明 | 返回完整 quota_plan 含 balance |

### 12.2 接口参数说明

#### 12.2.1 请求参数

##### URI 参数

| 参数名 | 类型 | 必填 | 说明 |
|--------|------|------|------|
| id | string | Y | API-Key 标识 |

#### 12.2.2 返回数据字段

| 参数名 | 类型 | 说明 |
|--------|------|------|
| unlimited | bool | 是否无限配额 |
| pass_when_no_enough_quota | bool | 配额不足时是否放行 |
| quota | int64 | 配额总量 |
| unit | string | 配额单位 |
| reset_period | string | 配额重置周期 |
| balance | object | 余额状态，包含 used 和 remaining |

### 12.3 测试场景总览

| 编号 | 场景 | 测试类型 | 简要说明 |
|------|------|---------|---------|
| AK-7-001 | 查询配额计划含 balance | 正常参数 | 返回完整 quota_plan |
| AK-7-002 | 查询无限配额 API-Key 的 quota-plan | 边界场景 | 验证行为 |
| AK-7-003 | 配额计划余额从 Redis 实时读取 | 正常参数 | balance 反映 Redis 实时剩余量 |

### 12.4 测试场景详细设计

#### 12.4.1 AK-7-001：查询配额计划含 balance（正常参数）

##### 设计思路

验证独立 quota-plan 接口返回完整配额计划与余额。

##### 前提数据准备

已创建非无限配额 API-Key。

##### 执行步骤

1. 发送 GET 请求到 `/open-api/v1/api-keys/{id}/quota-plan`。
2. 验证返回包含 `balance`。

##### 请求参数

URI：`id`

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| unlimited | false | Equals |
| quota | 与创建时一致 | Equals |
| balance | 非空对象 | IsObject |
| balance.used | 大于等于 0 | Gte(0) |
| balance.remaining | 大于等于 0 | Gte(0) |

---

#### 12.4.2 AK-7-002：查询无限配额 API-Key 的 quota-plan（边界场景）

##### 设计思路

验证查询无限配额 API-Key 的 quota-plan 行为。无限配额返回 `unlimited=true`，并带有 sentinel balance（`used=0`，`remaining=100000000`）。

##### 前提数据准备

已创建 `quota_plan.unlimited=true` 的 API-Key。

##### 执行步骤

1. 发送 GET 请求到 `/open-api/v1/api-keys/{id}/quota-plan`。
2. 验证返回 `unlimited=true`、`balance.used=0`、`balance.remaining=100000000`。

##### 请求参数

URI：`id`

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| unlimited | true | Equals |
| balance | 非空对象 | IsObject |
| balance.used | 0 | Equals |
| balance.remaining | 100000000 | Equals |

---

#### 12.4.3 AK-7-003：配额计划余额从 Redis 实时读取（正常参数）

##### 设计思路

验证独立 quota-plan 接口的 `balance` 从 Redis 实时读取，而非读取已删除的 `quota_balances` 表。

##### 前提数据准备

已创建非无限配额 API-Key。

##### 执行步骤

1. 创建 API-Key 并 PATCH 为非无限配额，`quota=100`。
2. 发送 GET 请求到 `/open-api/v1/api-keys/{id}/quota-plan`。
3. 验证返回 `balance.used=0`、`balance.remaining=100`（无使用量时剩余量等于 quota）。

> 注：当前集成测试使用内存 Mock Redis，测试进程无法直接写入 Redis 构造非零 used。非零 used 场景由 `model/quota`、`model/api_key` 单元测试覆盖。

##### 请求参数

URI：`id`

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| quota | 100 | Equals |
| balance | 非空对象 | IsObject |
| balance.used | 0 | Equals |
| balance.remaining | 100 | Equals |

---

#### 12.4.4 AK-7-004：查询 RMB 配额余额精度（正常参数）

##### 设计思路

验证 `unit=RMB` 时，`quota` 与 `balance.remaining` 支持 8 位小数精度，且余额从 Redis 实时读取。

##### 前提数据准备

已创建 `unit=RMB`、`quota=1000.12345678` 的 API-Key。

##### 执行步骤

1. 创建 API-Key 并 PATCH 为 `unit=RMB`、`quota=1000.12345678`。
2. 发送 GET 请求到 `/open-api/v1/api-keys/{id}/quota-plan`。
3. 验证返回 `unit=RMB`、`quota=1000.12345678`、`balance.used=0`、`balance.remaining=1000.12345678`。

> 注：当前集成测试使用内存 Mock Redis，测试进程无法直接写入 Redis 构造非零 used。RMB 精度场景由 `model/quota`、`model/api_key` 单元测试覆盖。

##### 请求参数

URI：`id`

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| unit | "RMB" | Equals |
| quota | 1000.12345678 | Equals |
| balance.used | 0 | Equals |
| balance.remaining | 1000.12345678 | Equals |

---

## 13. 重置配额余额

### 13.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | API-Key |
| 接口名称 | 重置配额余额 |
| 方法 | POST |
| 路径 | `/open-api/v1/api-keys/{id}/quota-plan/reset` |
| 说明 | 重置 API-Key 的配额余额 |

### 13.2 接口参数说明

#### 13.2.1 请求参数

##### URI 参数

| 参数名 | 类型 | 必填 | 说明 |
|--------|------|------|------|
| id | string | Y | API-Key 标识 |

##### Body 参数

| 参数名 | 类型 | 必填 | 说明 |
|--------|------|------|------|
| quota | int64 | N | 重置后的配额总量 |
| reason | string | N | 重置原因 |

#### 13.2.2 返回数据字段

| 参数名 | 类型 | 说明 |
|--------|------|------|
| id | string | API-Key 标识 |
| previous_quota | int64 | 重置前配额 |
| new_quota | int64 | 重置后配额 |
| balance | object | 余额变更详情 |
| balance.previous_remaining | int64 | 重置前剩余量 |
| balance.new_remaining | int64 | 重置后剩余量 |
| balance.used | int64 | 当前已用量 |

### 13.3 测试场景总览

| 编号 | 场景 | 测试类型 | 简要说明 |
|------|------|---------|---------|
| AK-8-001 | 重置配额余额 | 正常参数 | used=0，new_remaining=previous_quota |
| AK-8-002 | 重置并修改 quota | 正常参数 | new_quota 和 new_remaining 同步更新 |
| AK-8-003 | 重置 RMB 配额余额 | 正常参数 | 8 位小数精度保持，`previous_quota=100.5`、`new_quota=200.8888` |
| AK-8-004 | 重置 RMB 配额超过 9000 万元上限 | 合法性条件 | 验证 ErrNum=422 |
| AK-8-005 | 重置 RMB 配额八位小数 | 边界值 | 前置 `0.14`、重置 `1000.12345678`，回读误差 ≤ 1e-8（issue #293） |
| AK-8-006 | 重置 RMB 配额九位小数 | 合法性条件 | 验证 ErrNum=422，文案指向小数位（issue #293） |

### 13.4 测试场景详细设计

#### 13.4.1 AK-8-001：重置配额余额（正常参数）

##### 设计思路

验证不传 quota 时按当前 quota 重置余额。

##### 前提数据准备

已创建非无限配额 API-Key。

##### 执行步骤

1. 发送 POST 请求到 `/open-api/v1/api-keys/{id}/quota-plan/reset`。
2. 验证返回的 `balance.used=0`，`new_remaining=previous_quota`。

##### 请求参数

```json
{
    "reason": "test reset"
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| id | 与 URI 一致 | Equals |
| previous_quota | 与当前 quota 一致 | Equals |
| new_quota | 与 previous_quota 一致 | Equals |
| balance.used | 0 | Equals |
| balance.new_remaining | 与 new_quota 一致 | Equals |

---

#### 13.4.2 AK-8-002：重置并修改 quota（正常参数）

##### 设计思路

验证传入 quota 时同步更新 quota 并重置余额。

##### 前提数据准备

已创建非无限配额 API-Key。

##### 执行步骤

1. 发送 POST 请求，传入新的 `quota`。
2. 验证返回的 `new_quota` 和 `new_remaining` 均为新值，`used=0`。

##### 请求参数

```json
{
    "quota": 500000,
    "reason": "adjust"
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| new_quota | 500000 | Equals |
| balance.new_remaining | 500000 | Equals |
| balance.used | 0 | Equals |

---

#### 13.4.3 AK-8-003：重置 RMB 配额余额（正常参数）

##### 设计思路

验证 `unit=RMB` 时重置配额可指定小数新配额，余额精度保持 8 位小数。

##### 前提数据准备

已创建 `unit=RMB`、`quota=100.5` 的 API-Key，并产生一定用量。

##### 执行步骤

1. 发送 POST 请求到 `/open-api/v1/api-keys/{id}/quota-plan/reset`，`quota=200.8888`。
2. 验证返回 `previous_quota=100.5`、`new_quota=200.8888`。
3. 验证 `balance.used=0`、`balance.new_remaining=200.8888`。

##### 请求参数

```json
{
    "quota": 200.8888,
    "reason": "adjust rmb quota"
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| previous_quota | 100.5 | Equals |
| new_quota | 200.8888 | Equals |
| balance.used | 0 | Equals |
| balance.new_remaining | 200.8888 | Equals |

---

#### 13.4.4 AK-8-004 ~ AK-8-006：RMB 重置配额的边界条件（issue #293）

##### 设计思路

重置接口（`POST /open-api/v1/api-keys/{id}/quota-plan/reset`）复用 `validate.QuotaValue`，
因此与创建/更新共享同一套小数位判据。本组同时钉死上限与小数位两条边界，并让前置配额写入
经 `testutil.MustPatch` 断言业务成功——前置被 422 拒绝会让后续断言以误导形式失败（如「used 实得 0」）。

##### 执行步骤与预期

| TC | 前置 `quota` | 请求 `quota` | 预期 |
|----|--------------|--------------|------|
| AK-8-004 | `100.5` | `90000000.01` | 422（上限） |
| AK-8-005 | `0.14` | `1000.12345678` | 200；`previous_quota=0.14`、`new_quota=1000.12345678`、`balance.used=0`、`balance.new_remaining=1000.12345678`（误差 ≤ 1e-8） |
| AK-8-006 | `200.8888` | `100.123456789` | 422（小数位） |

---

## 14. 更新配额计划时的余额调整

### 14.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | API-Key |
| 接口名称 | 更新配额计划（余额差异化调整） |
| 方法 | `PUT` / `PATCH` |
| 路径 | `/open-api/v1/api-keys/{id}` |
| 说明 | 当请求体中包含 `quota_plan` 且 `quota`/`unit`/`unlimited` 任一发生变化时，调整 Redis 余额：`quota` 变化且单位不变时保留 used，`unit` 变化或 `unlimited` 切换时重置；普通属性修改不触发余额变更。 |

### 14.2 测试场景总览

| 编号 | 场景 | 测试类型 | 简要说明 |
|------|------|---------|---------|
| AK-9-001 | 仅修改 quota（total_token）保留 used | 正常参数 | 无使用量时 `remaining=新 quota`；非零 used 由单元测试覆盖 |
| AK-9-002 | RMB 配额仅修改 quota 保留 used | 正常参数 | 无使用量时精度保持 8 位；非零 used 由单元测试覆盖 |
| AK-9-003 | 修改 unit 重置 used 与 remaining | 正常参数 | `used=0`，`remaining=新 quota` |
| AK-9-004 | unlimited false -> true 重置为 sentinel | 正常参数 | `used=0`，`remaining=100000000` |
| AK-9-005 | unlimited true -> false 按新 quota 初始化 | 正常参数 | `used=0`，`remaining=新 quota` |
| AK-9-006 | 普通属性修改不影响配额余额 | 正常参数 | 修改 `enabled`/`description` 等，余额不变 |
| AK-9-007 | 仅修改 quota（单位不变）时保留非零 used | 正常参数 | 预置 Redis 剩余 400（used=600），修改 quota 为 800 后 `used=600`、`remaining=200` |
| AK-9-008 | RMB 配额仅修改 quota 时保留非零 used | 正常参数 | 预置 Redis 剩余 400.0000（used=600.1234），修改 quota 为 800 后 `used=600.1234`、`remaining=199.8766` |
| AK-9-009 | 配额总量修改为 0 后剩余额度展示清零、欠费保留在 Redis（回归 issue #136 / #1476） | 正常参数 | 预置 Redis 剩余 400（used=600），修改 quota 为 0 后 `remaining=0`（展示钳零）、`used=600`，Redis 余额为 **-600**（issue #1476：不再钳零，欠费保留） |
| AK-9-010 | RMB 配额总量修改为 0 后剩余额度展示清零、欠费保留在 Redis | 正常参数 | 预置 Redis 剩余 400.0000（used=600.1234），修改 quota 为 0 后 `remaining=0`、`used=600.1234`，Redis 余额为 **-600.1234** |
| AK-9-011 | 欠费余额（Redis 为负）下 used 超 quota、remaining 展示 0 | 正常参数 | 预置 Redis 余额 -100（used=1100 > quota=1000）后查询，`used=1100`、`remaining=0`（issue #1476） |
| AK-9-012 | 欠费状态下调大配额仍不足时 remaining 保持为负 | 正常参数 | 预置余额 -100（used=1100），quota 调到 1050 后 Redis 为 **-50**、`used=1100`、`remaining=0`（欠费不被凭空抹掉） |
| AK-9-013 | 欠费状态下调大配额覆盖欠费后 remaining 转正 | 正常参数 | 预置余额 -100（used=1100），quota 调到 2000 后 Redis 为 **900**、`used=1100`、`remaining=900` |

### 14.3 测试场景详细设计

> 说明：本组集成测试使用嵌入式 Redis（miniredis），测试进程可通过 `ServerManager.SetQuotaRemaining` / `GetQuotaRemaining` 直接读写 Redis，因此非零 used 路径（AK-9-007/008）、quota 清零路径（AK-9-009/010）与欠费/超额路径（AK-9-011/012/013，issue #1476）均在集成测试中覆盖。

#### 14.3.1 AK-9-001：仅修改 quota（total_token）保留 used

##### 设计思路

验证单位不变、仅调额时，历史已用量 `used` 被保留，`remaining = 新 quota - used`（issue #1476 起不再钳零，可为负，见 14.3.12）。

##### 前提数据准备

已创建 `unit=total_token`、`quota=1000` 的 API-Key。

##### 执行步骤

1. 发送 PATCH 请求，仅修改 `quota_plan.quota=500`（同单位）。
2. 通过 GET `/api-keys/{id}/quota-plan` 查询余额。
3. 验证 `balance.used=0`、`balance.remaining=500`（无使用量时）。

##### 请求参数

```json
{
    "quota_plan": {
        "unlimited": false,
        "quota": 500,
        "unit": "total_token"
    }
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| quota_plan.quota | 500 | Equals |
| balance.used | 0 | Equals |
| balance.remaining | 500 | Equals |

---

#### 14.3.2 AK-9-002：RMB 配额仅修改 quota 保留 used

##### 设计思路

验证 `unit=RMB` 时，仅调额同样保留 `used`，小数计算精度保持 8 位。

##### 前提数据准备

已创建 `unit=RMB`、`quota=1000.1234` 的 API-Key。

##### 执行步骤

1. 发送 PATCH 请求，`quota_plan.quota=800.0000`。
2. 查询 quota-plan 接口。
3. 验证 `balance.used=0`、`balance.remaining=800.0000`（无使用量时）。

##### 请求参数

```json
{
    "quota_plan": {
        "unlimited": false,
        "quota": 800.0000,
        "unit": "RMB"
    }
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| quota_plan.quota | 800.0000 | InDelta(1e-5) |
| balance.used | 0 | InDelta(1e-5) |
| balance.remaining | 800.0000 | InDelta(1e-5) |

---

#### 14.3.3 AK-9-003：修改 unit 重置 used 与 remaining

##### 设计思路

验证 `unit` 变化时，由于新旧单位无法直接换算，`used` 清零并按新 quota 重置。

##### 前提数据准备

已创建 `unit=total_token`、`quota=1000` 的 API-Key。

##### 执行步骤

1. 发送 PATCH 请求，将 `unit` 改为 `RMB`，`quota=888.88`。
2. 查询 quota-plan 接口。
3. 验证 `balance.used=0`、`balance.remaining=888.88`。

##### 请求参数

```json
{
    "quota_plan": {
        "unlimited": false,
        "quota": 888.88,
        "unit": "RMB"
    }
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| quota_plan.unit | "RMB" | Equals |
| balance.used | 0 | Equals |
| balance.remaining | 888.88 | InDelta(1e-5) |

---

#### 14.3.4 AK-9-004：unlimited 由 false 改为 true 重置为 sentinel

##### 设计思路

验证切换为无限配额时，`used` 清零，`remaining` 置为 sentinel 值 `100000000`。

##### 前提数据准备

已创建有限配额 API-Key。

##### 执行步骤

1. 发送 PATCH 请求，`quota_plan.unlimited=true`。
2. 查询 quota-plan 接口。
3. 验证 `balance.used=0`、`balance.remaining=100000000`。

##### 请求参数

```json
{
    "quota_plan": {
        "unlimited": true
    }
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| quota_plan.unlimited | true | Equals |
| balance.used | 0 | Equals |
| balance.remaining | 100000000 | Equals |

---

#### 14.3.5 AK-9-005：unlimited 由 true 改为 false 按新 quota 初始化

##### 设计思路

验证从无限配额切回有限配额时，按新 `quota` 初始化余额。

##### 前提数据准备

已创建 `unlimited=true` 的 API-Key。

##### 执行步骤

1. 发送 PATCH 请求，`quota_plan.unlimited=false`、`quota=500`、`unit=total_token`。
2. 查询 quota-plan 接口。
3. 验证 `balance.used=0`、`balance.remaining=500`。

##### 请求参数

```json
{
    "quota_plan": {
        "unlimited": false,
        "quota": 500,
        "unit": "total_token"
    }
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| quota_plan.unlimited | false | Equals |
| balance.used | 0 | Equals |
| balance.remaining | 500 | Equals |

---

#### 14.3.6 AK-9-006：普通属性修改不影响配额余额

##### 设计思路

验证仅修改 API-Key 普通属性（如 `enabled`、`description`）时，不触发 `ApplyQuotaPlanChange`，余额保持不变。

##### 前提数据准备

已创建有限配额 API-Key。

##### 执行步骤

1. 发送 PATCH 请求，修改 `enabled=false`、`description="updated-desc"`。
2. 查询 quota-plan 接口。
3. 验证 `balance.used=0`、`balance.remaining=1000`（未变更）。

##### 请求参数

```json
{
    "enabled": false,
    "description": "updated-desc"
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| enabled | false | Equals |
| balance.used | 0 | Equals |
| balance.remaining | 1000 | Equals |

---


#### 14.3.7 AK-9-007：仅修改 quota（total_token）保留非零 used

##### 设计思路

验证“仅修改 quota、单位不变”时保留已使用量：预置 Redis 剩余 400（即 used=600），将 quota 从 1000 修改为 800 后，`used` 保持 600，`remaining` 调整为 200。

##### 前提数据准备

已创建有限配额 API-Key（total_token / RMB），并通过 `ServerManager.SetQuotaRemaining` 预置 Redis 余额。

##### 执行步骤

1. 发送 PATCH 请求修改 `quota_plan.quota`。
2. 查询 quota-plan 接口并校验 `balance`。
3. 通过 `ServerManager.GetQuotaRemaining` 校验 Redis 余额。

##### 请求参数

```json
{
    "quota_plan": {
        "unlimited": false,
        "quota": 800,
        "unit": "total_token"
    }
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| balance.used | 600 | Equals |
| balance.remaining | 200 | Equals |
| Redis 余额（`GetQuotaRemaining`） | 200 | Equals |

#### 14.3.8 AK-9-008：RMB 配额仅修改 quota 保留非零 used

##### 设计思路

验证 RMB 配额“仅修改 quota、单位不变”时保留已使用量（精度 1e-8 元）：预置 Redis 剩余 400.0000（used=600.1234），将 quota 从 1000.1234 修改为 800.0000 后，`used` 保持 600.1234，`remaining` 调整为 199.8766。

##### 前提数据准备

已创建有限配额 API-Key（total_token / RMB），并通过 `ServerManager.SetQuotaRemaining` 预置 Redis 余额。

##### 执行步骤

1. 发送 PATCH 请求修改 `quota_plan.quota`。
2. 查询 quota-plan 接口并校验 `balance`。
3. 通过 `ServerManager.GetQuotaRemaining` 校验 Redis 余额。

##### 请求参数

```json
{
    "quota_plan": {
        "unlimited": false,
        "quota": 800.0000,
        "unit": "RMB"
    }
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| balance.used | 600.1234 | Equals |
| balance.remaining | 199.8766 | Equals |
| Redis 余额（`GetQuotaRemaining`） | 199.8766 | Equals |

#### 14.3.9 AK-9-009：配额总量修改为 0 后剩余额度展示清零、欠费保留在 Redis（回归 issue #136 / #1476）

##### 设计思路

回归 [ai-gateway-api#136](https://github.com/rainway-ai-gateway/ai-gateway-api/issues/136)：预置 Redis 剩余 400（used=600），将 total_token 配额总量修改为 0 后，`remaining` 展示清零（对外钳 0）、`used` 如实为 600。issue #1476 起调额不再对 `targetRemaining = 新quota - used` 钳零：Redis 余额为 **-600**，欠费保留在余额中（负值表示新配额仍不足以覆盖已用量，BFE 鉴权继续以 QuotaExhausted 拒绝）。

##### 前提数据准备

已创建有限配额 API-Key（total_token / RMB），并通过 `ServerManager.SetQuotaRemaining` 预置 Redis 余额。

##### 执行步骤

1. 发送 PATCH 请求修改 `quota_plan.quota`。
2. 查询 quota-plan 接口并校验 `balance`。
3. 通过 `ServerManager.GetQuotaRemaining` 校验 Redis 余额。

##### 请求参数

```json
{
    "quota_plan": {
        "unlimited": false,
        "quota": 0,
        "unit": "total_token"
    }
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| balance.used | 600 | Equals |
| balance.remaining | 0 | Equals |
| Redis 余额（`GetQuotaRemaining`） | -600 | Equals |

#### 14.3.10 AK-9-010：RMB 配额总量修改为 0 后剩余额度展示清零、欠费保留在 Redis

##### 设计思路

RMB 配额的 quota 清零场景：预置 Redis 剩余 400.0000（used=600.1234），将 quota 从 1000.1234 修改为 0 后，`remaining` 展示清零、`used` 如实为 600.1234；issue #1476 起 Redis 余额保留为 **-600.1234**（1e-8 定点口径），不再钳零。

##### 前提数据准备

已创建有限配额 API-Key（total_token / RMB），并通过 `ServerManager.SetQuotaRemaining` 预置 Redis 余额。

##### 执行步骤

1. 发送 PATCH 请求修改 `quota_plan.quota`。
2. 查询 quota-plan 接口并校验 `balance`。
3. 通过 `ServerManager.GetQuotaRemaining` 校验 Redis 余额。

##### 请求参数

```json
{
    "quota_plan": {
        "unlimited": false,
        "quota": 0,
        "unit": "RMB"
    }
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| balance.used | 600.1234 | Equals |
| balance.remaining | 0 | Equals |
| Redis 余额（`GetQuotaRemaining`） | -600.1234 | Equals |

#### 14.3.11 AK-9-011：欠费余额（Redis 为负）下 used 超 quota、remaining 展示 0

##### 设计思路

issue #1476：BFE 扣减改为全额执行后余额可为负（越过配额边界的用量不再被丢弃）。预置 Redis 余额 -100，`used = quota - remaining = 1000 - (-100) = 1100`，允许大于 quota；对外展示的 `remaining` 钳 0。修复前该场景 remaining 被钳 0，used 恒等于 quota=1000，超额 100 不可见。

##### 前提数据准备

已创建有限配额 API-Key（quota=1000，total_token），并通过 `ServerManager.SetQuotaRemaining(apiKeyValue, -100, "total_token")` 模拟欠费。

##### 执行步骤

1. 查询 quota-plan 接口并校验 `balance`。

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| balance.used | 1100 | Equals |
| balance.remaining | 0 | Equals |

#### 14.3.12 AK-9-012：欠费状态下调大配额仍不足时 remaining 保持为负

##### 设计思路

issue #1476：`adjustQuota` 的 `targetRemaining = 新quota - used` 不再钳零。欠费状态（余额 -100，used=1100）下将 quota 调到 1050：`targetRemaining = 1050 - 1100 = -50` 写入 Redis，欠费不被调额凭空抹掉；`used` 保持 1100、展示 `remaining` 为 0，BFE 鉴权继续拒绝。修复前 -50 被钳为 0，欠费 50 被凭空清除。

##### 前提数据准备

已创建有限配额 API-Key（quota=1000，total_token），预置 Redis 余额 -100。

##### 执行步骤

1. 发送 PATCH 请求修改 `quota_plan.quota` 为 1050。
2. 查询 quota-plan 接口并校验 `balance`。
3. 通过 `ServerManager.GetQuotaRemaining` 校验 Redis 余额。

##### 请求参数

```json
{
    "quota_plan": {
        "unlimited": false,
        "quota": 1050,
        "unit": "total_token"
    }
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| balance.used | 1100 | Equals |
| balance.remaining | 0 | Equals |
| Redis 余额（`GetQuotaRemaining`） | -50 | Equals |

#### 14.3.13 AK-9-013：欠费状态下调大配额覆盖欠费后 remaining 转正

##### 设计思路

issue #1476：欠费状态（余额 -100，used=1100）下将 quota 调到 2000，`targetRemaining = 2000 - 1100 = 900`，鉴权恢复放行；`used` 保持 1100、`remaining` 展示 900。

##### 前提数据准备

已创建有限配额 API-Key（quota=1000，total_token），预置 Redis 余额 -100。

##### 执行步骤

1. 发送 PATCH 请求修改 `quota_plan.quota` 为 2000。
2. 查询 quota-plan 接口并校验 `balance`。
3. 通过 `ServerManager.GetQuotaRemaining` 校验 Redis 余额。

##### 请求参数

```json
{
    "quota_plan": {
        "unlimited": false,
        "quota": 2000,
        "unit": "total_token"
    }
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| balance.used | 1100 | Equals |
| balance.remaining | 900 | Equals |
| Redis 余额（`GetQuotaRemaining`） | 900 | Equals |

## 15. 依赖与数据准备

1. **Entity 数据**：AK 挂载用例需要预先创建 Entity-Type 与 Entity。
2. **证书/集群**：如测试 route_rules 中 `ClusterName` 有效性，可预先创建 Cluster。
3. **Redis Mock**：配额余额相关用例依赖测试环境内存 Redis Mock。
4. **外部 key 唯一性**：导入 key 用例需保证 key 在测试数据库中全局唯一。

## 16. 注意事项

1. v0.3.0 已删除 `/api-keys/actions/generate`，测试方案不再覆盖该接口。
2. 创建/更新接口返回的 `quota_plan` 不含 `balance`；仅列表、详情及独立 quota-plan 接口含 `balance`。
3. 更新接口传入 `key` 不生效，应在用例中显式断言 `key` 未变化。
4. 测试环境 `SkipTokenValidate=true`，无需构造真实 Token。
5. 同一模块内测试共享数据库，注意每个用例清理自身产生的 API-Key，避免名称/key 冲突。

## 17. 批量限流 batch_limits 专项（AK-BL，2026-10-07 批量与异步任务支持一期）

### 17.1 测试目标

验证 `rate_limit_policy.rules.batch_limits` 内嵌对象（四维度批量限流：
`max_create_rpm` / `max_active_batches` / `max_file_bytes` /
`max_file_lines`）在创建、校验与 InnerAPI 导出链路上的行为：

- 创建 api-key 内嵌四维度成功且回读一致；
- 负维度值被拒绝（422，项目参数错误码约定）；
- InnerAPI `GET /inner-api/v1/configs/rate-limit-policy` 导出
  `rules.batch` 段，含 `redis_key`（实现全限定形态
  `default_bfe_rlp-{policyID}_RL_BATCH_rlp-{policyID}_rpm`，
  见 `model/shared.BuildBatchRateLimitRedisKey`）；
- 不带 batch_limits 的策略无 `rules.batch` 段；
- `max_create_rpm=0` 时不生成 `redis_key`（计数 Key 仅在
  max_create_rpm>0 时需要；文件上限与在途上限无 Key）。

### 17.2 测试场景总览

| 编号 | 场景 | 测试类型 | 简要说明 |
|------|------|---------|---------|
| AK-BL-1-001 | 创建内嵌 batch_limits 四维度 | 正常参数 | 创建成功，回读四维度一致 |
| AK-BL-1-002 | 负维度值 | 异常参数 | 四个维度各一例负值，返回 422 |
| AK-BL-1-003 | 导出 rules.batch + redis_key | 返回数据 | 导出段四维度一致；redis_key 含 RL_BATCH |
| AK-BL-1-004 | 无 batch_limits 策略无 batch 段 | 返回数据 | 对照策略 rules.batch 缺失 |
| AK-BL-1-005 | max_create_rpm=0 无 redis_key | 边界值 | batch 段存在但 redis_key 省略 |

### 17.3 目录结构

```
api_key/
├── ...
└── batch_limits/
    └── batch_limits_test.go
```

### 17.4 断言要点

- 回读链路：GET `/open-api/v1/api-keys/{id}` →
  `rate_limit_policy.rules.batch_limits` 四维度逐字段 Equals；
- 导出链路定位策略：`ApikeyRateLimitPolicyBindings[apiKeyValue] →
  RateLimitPolicies[policyKey]`（复用 innerapi rate_limit_policy 导出
  用例的取数方式）；`rules.batch` 以 `json.RawMessage` 判定存在性；
- 参数错误码按项目约定为 **422**（00-common.md：422=参数不合法）。

