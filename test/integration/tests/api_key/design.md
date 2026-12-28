# API-Key 测试用例设计文档

## 1. 模块概述

API-Key 模块负责 API-Key 的管理，包括创建、查询、更新、删除 API-Key；管理 API-Key 的配额计划（QuotaPlan）、限流策略（RateLimitPolicy）、路由规则（RouteRules）及 Entity 挂载关系。v0.3.0 起支持导入外部 `key`，且列表/详情接口的 `quota_plan` 包含实时 `balance`；`PUT/PATCH` 更新时 `key` 字段忽略。配额计划 `unit` 支持 `total_token` 与 `RMB`，金额型配额使用 `DECIMAL(18,8)` 存储，余额从 Redis 实时读取，精度为 1e8。列表查询在服务端采用关联对象批量预加载与 `COUNT(*)` 计算 `pagination.total`（issue #337），返回完整 `quota_plan`（含 `balance`）/`rate_limit_policy`/`route_rules`/`entity`；列表与详情均不返回顶层 `remaining_quota` 字段，剩余额度统一读取 `quota_plan.balance.remaining`。

## 2. 接口列表

| 编号 | 接口名称 | 方法 | 路径 | 说明 |
|------|----------|------|------|------|
| AK-1 | 创建 API-Key | POST | `/open-api/v1/api-keys` | 支持传入外部 key |
| AK-2 | 查询 API-Key 列表 | GET | `/open-api/v1/api-keys` | 分页列表，quota_plan 含 balance |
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
| 查询 API-Key 列表 | 13 |
| 查询单个 API-Key | 2 |
| 全量更新 API-Key | 5 |
| 部分更新 API-Key | 5 |
| 删除 API-Key | 2 |
| 查询配额计划 | 4 |
| 重置配额余额 | 3 |
| 更新配额计划（余额差异化调整） | 6 |
| batch_limits 专项（AK-BL） | 5 |
| **合计** | **56** |

## 4. 认证方式

测试环境配置 `SkipTokenValidate=true`，所有请求无需携带认证头。

## 5. 目录结构

```
api_key/
├── design.md
├── create/
│   └── create_test.go
├── list/
│   └── list_test.go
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
| 说明 | 分页列表，quota_plan 含 balance |

### 7.2 接口参数说明

#### 7.2.1 请求参数

##### Query 参数

| 参数名 | 类型 | 必填 | 说明 |
|--------|------|------|------|
| page | int | N | 页码，默认 1 |
| page_size | int | N | 每页条数，默认 20，最大 100 |
| enabled | bool | N | 是否启用过滤 |
| entity_id | string | N | 按挂载的 Entity ID 过滤 |
| unlimited_quota | bool | N | 是否无限配额过滤 |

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

## 8. 查询单个 API-Key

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

