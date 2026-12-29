# Entity 测试用例设计文档

## 1. 模块概述

Entity 模块用于管理组织架构实体（部门、团队、项目、个人等），支持层级关系、模型黑白名单、配额计划、限流策略、路由规则。v0.3.0 列表接口明确为分页结构 `{list, pagination}`；创建、列表、详情、PUT、PATCH 返回中 `quota_plan` 均包含实时 `balance`（`used`/`remaining`，无限配额返回 sentinel `used=0, remaining=100000000`；此前文档写「不含 balance」属滞后描述，已随 `entities.md` 对齐更正）。配额计划 `unit` 支持 `total_token` 与 `RMB`，金额型配额使用 `DECIMAL(18,8)` 存储，余额从 Redis 实时读取，精度为 1e8。

分页与性能契约（#303 后续修订及 2026-12-29 Entity 列表性能优化）：`GET /entities` **未传 `page`/`page_size`（含空串）时返回全部匹配记录**（`page=1, page_size=total`），显式传分页参数时按 `ResolvePagination` clamp（非法值不返回 422）。前端 `EntityList` 无参拉全量本地分页/搜索/排序，本次不改前端与任何 Query 参数；显式分页的 `total` 服务端改由 `CountEntityList`（`SELECT count(*)`）计算，列表关联对象（`quota_plan`/`rate_limit_policy`/`route_rules`）由 Model 层批量 `IN` 预加载，列表默认按主键 `id ASC` 稳定排序。删除 Entity 的子节点检查、删除 Entity-Type 的类型引用检查、创建 Entity 的同名检查均改为 `CountEntityList`，外部 409/重复冲突行为不变。

Entity ID 生成机制（issue #132）：未显式指定 `id` 时，系统从数据库序列表 `entity_id_seq` 原子分配序号，生成 `entity-{seq}` 形式的 ID。序号单调递增、分配即消耗，删除 Entity 后不回退，保证旧 ID 永不复用（避免 ABA 身份混淆）；显式传入 `id` 时保留唯一性查重，`uk_entity_id` 唯一索引作为最终一致性防线。

## 2. 接口列表

| 编号 | 接口名称 | 方法 | 路径 | 说明 |
|------|----------|------|------|------|
| E-1 | 创建 Entity | POST | `/open-api/v1/entities` | - |
| E-2 | 查询 Entity 列表 | GET | `/open-api/v1/entities` | 无参全量或显式分页，quota_plan 含 balance |
| E-3 | 查询单个 Entity | GET | `/open-api/v1/entities/{id}` | - |
| E-4 | 全量更新 Entity | PUT | `/open-api/v1/entities/{id}` | type 不可改 |
| E-5 | 部分更新 Entity | PATCH | `/open-api/v1/entities/{id}` | - |
| E-6 | 删除 Entity | DELETE | `/open-api/v1/entities/{id}` | 有子节点或被挂载时禁止删除 |
| E-7 | 查询配额计划 | GET | `/open-api/v1/entities/{id}/quota-plan` | 含 balance |
| E-8 | 重置配额余额 | POST | `/open-api/v1/entities/{id}/quota-plan/reset` | - |
| E-9 | 更新配额计划（余额差异化调整） | PUT/PATCH | `/open-api/v1/entities/{id}` | 变更 quota_plan 时调整 Redis 余额：quota 变化保留 used，unit/unlimited 变化重置 |

## 3. 测试用例统计

| 接口 | 测试用例数 |
|------|-----------|
| 创建 Entity | 30 |
| 查询 Entity 列表 | 12 |
| 查询单个 Entity | 2 |
| 全量更新 Entity | 6 |
| 部分更新 Entity | 4 |
| 删除 Entity | 5 |
| 查询配额计划 | 2 |
| 重置配额余额 | 3 |
| 更新配额计划（余额差异化调整） | 6 |
| **合计** | **68** |

> 统计口径说明：查询列表行与 §7.3 总览一致（含补登代码中已有但原 design.md 漏登的 `E-2-004`~`E-2-008` 共 5 例，以及本次新增 `E-2-009`~`E-2-012` 共 4 例）；删除行补登本次新增 `E-6-005`；其余接口行沿用原文档统计未重算（合计按列表 +9、删除 +1 同步由 58 调整为 68）。

## 4. 认证方式

测试环境配置 `SkipTokenValidate=true`，所有请求无需携带认证头。

## 5. 目录结构

```
entity/
├── design.md
├── create/
│   └── create_test.go
├── list/
│   ├── list_test.go
│   └── perf_count_test.go          # E-2-012 SQL 常数级性能锁（独立实例 sql_access 指标）
├── detail/
│   └── detail_test.go
├── full_update/
│   └── full_update_test.go
├── partial_update/
│   └── partial_update_test.go
├── delete/
│   └── delete_test.go
├── quota_plan/
│   └── quota_plan_test.go
├── quota_reset/
│   └── quota_reset_test.go
└── quota_update/
    └── quota_update_test.go
```

## 6. 创建 Entity

### 6.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | Entity |
| 接口名称 | 创建 Entity |
| 方法 | POST |
| 路径 | `/open-api/v1/entities` |
| 说明 | 创建组织架构实体 |

### 6.2 接口参数说明

#### 6.2.1 请求参数

##### Body 参数

| 参数名 | 类型 | 必填 | 说明 | 合法性条件 |
|--------|------|------|------|------------|
| id | string | N | Entity 唯一标识；不传时系统自动生成 `entity-{seq}`（seq 从 `entity_id_seq` 序列表原子分配，单调不回退） | 全局唯一（`uk_entity_id` 约束），重复返回 422 |
| name | string | Y | Entity 名称，全局唯一 | 长度 1-64；不能包含控制字符；不能有首尾空白；全局唯一 |
| type | string | Y | Entity 类型，必须引用已定义的 Entity-Type | 必须为已存在的 EntityTypeName |
| parent_id | string | N | 父 Entity ID，为空表示根节点 | 若非空，父 Entity 必须存在，且其父类型的 level 必须小于当前类型的 level |
| allow_models | []string | N | 允许访问的模型白名单，默认 ["*"] | 每个元素为 AIModel |
| block_models | []string | N | 禁止访问的模型黑名单，默认 [] | 每个元素为非空字符串 |
| quota_plan | object | N | 配额计划，同 API-Key quota_plan 结构（不含 balance） | `quota` ≥0；`unit` ∈ {`total_token`, `RMB`}；`reset_period` ∈ {never, weekly, monthly} |
| rate_limit_policy | object | N | 限流策略 | 同 RateLimitPolicy 类型 |
| route_rules | object | N | 路由规则 | 同 RouteRules 类型 |

#### 6.2.2 返回数据字段

| 参数名 | 类型 | 说明 |
|--------|------|------|
| id | string | Entity 唯一标识，格式 `entity-{seq}`（未显式传入时由系统从 `entity_id_seq` 序列表原子分配） |
| name | string | Entity 名称 |
| type | string | Entity 类型 |
| parent_id | string | 父 Entity ID |
| allow_models | []string | 允许访问的模型白名单 |
| block_models | []string | 禁止访问的模型黑名单 |
| quota_plan | object | 配额计划（不含 balance） |
| rate_limit_policy | object | 限流策略 |
| route_rules | object | 路由规则 |
| create_time | int64 | 创建时间 |
| update_time | int64 | 更新时间 |

### 6.3 测试场景总览

| 编号 | 场景 | 测试类型 | 简要说明 |
|------|------|---------|---------|
| E-1-001 | 创建 Entity（仅必填） | 正常参数 | 验证默认值 |
| E-1-002 | 创建 Entity（含 quota_plan） | 正常参数 | 验证嵌套结构 |
| E-1-003 | 缺少 name | 必填校验 | 验证 ErrNum=422 |
| E-1-004 | 缺少 type | 必填校验 | 验证 ErrNum=422 |
| E-1-005 | type 不存在 | 异常参数 | 验证 ErrNum=404 或 422 |
| E-1-006 | 重复 name | 业务规则 | 验证 ErrNum=555/556 |
| E-1-007 | 创建层级 Entity（合法 parent） | 正常参数 | 父 level 小于子 |
| E-1-008 | 创建层级 Entity（非法 parent level） | 异常参数 | 父 level 必须小于子 |
| E-1-009 | type 格式非法（含大写） | 合法性条件 | 验证 ErrNum=422 |
| E-1-010 | Entity name 包含首尾空白 | 合法性条件 | 验证 ErrNum=422 |
| E-1-011 | 创建 Entity 并指定 RMB 配额 | 正常参数 | `quota=5555.5555`，回读余额一致 |
| E-1-029 | Entity RMB 配额两位小数 | 边界值 | `quota=0.28`（issue #293 回归锚点，修复前必失败） |
| E-1-030 | Entity RMB 配额四位小数 | 边界值 | `quota=600.1234`（issue #293 回归锚点，修复前必失败） |
| E-1-031 | Entity RMB 配额八位小数 | 边界值 | `quota=1000.12345678` |
| E-1-032 | Entity RMB 配额九位小数 | 合法性条件 | 验证 ErrNum=422，文案指向小数位 |
| E-1-033 | Entity RMB 配额八位小数且超 9000 万元上限 | 合法性条件 | 验证 ErrNum=422，文案指向上限 |
| E-1-103 | MySQL 后端 700 并发创建（自动 id） | 并发语义 | 50 goroutine × 14 全部 2xx、id 全局唯一、无 422 Duplicate/500（fixes #132；需 `AIAPI_MYSQL_DSN`，`-tags mysql`） |
| E-1-019 | Entity name 含 `@`（`用户名@项目名` 形式） | 合法性条件 | 验证 ErrNum=200（Issue #135 放开 `@`） |
| E-1-020 | Entity name 以 `@` 开头 | 合法性条件 | 验证 ErrNum=422 |
| E-1-021 | Entity name 以 `@` 结尾 | 合法性条件 | 验证 ErrNum=422 |
| E-1-022 | Entity name 含 `@` 以外的特殊字符 | 合法性条件 | 验证 ErrNum=422 |
| E-1-027 | 创建 Entity 省略 allow_models 默认 `["*"]` | 契约钉死 | 创建响应与 GET 回读 allow_models 均为 `["*"]`、block_models 为 `[]`（issue #202） |
| E-1-028 | 创建 Entity 显式指定 allow_models 原样回读 | 正常参数 | 显式 `["gpt-4"]` 创建响应与 GET 回读一致，防默认回填误伤（issue #202） |
| E-1-101 | 自动生成 ID 格式为 entity-N | 返回数据 | 未传 id 时返回 `entity-{正整数}` 格式 ID |
| E-1-102 | 连续创建 Entity ID 单调递增 | 业务规则 | 串行创建 5 个，ID 序号严格递增 |

### 6.4 测试场景详细设计

#### 6.4.1 E-1-001：创建 Entity（仅必填）

##### 设计思路

验证仅传必填字段时，默认值正确填充，并返回系统生成的 id。

##### 前提数据准备

已创建 Entity-Type `department`。

##### 执行步骤

1. 发送 POST 请求到 `/open-api/v1/entities`。
2. 验证返回结构和默认值。

##### 请求参数

```json
{
    "name": "ent_root",
    "type": "department"
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| id | 非空字符串 | NotEmpty |
| name | "ent_root" | Equals |
| type | "department" | Equals |
| parent_id | null 或空字符串 | IsNullOrEmpty |
| allow_models | ["*"] | Equals |
| block_models | [] | IsEmpty |
| quota_plan | 非空对象 | IsObject |
| rate_limit_policy | 非空对象 | IsObject |
| route_rules | 非空对象 | IsObject |
| quota_plan.balance | 不存在 | NotExists |

---

#### 6.4.2 E-1-002：创建 Entity（含 quota_plan）

##### 设计思路

验证传入完整嵌套结构时，返回的 `quota_plan` 与输入一致且不含 `balance`。

##### 前提数据准备

已创建 Entity-Type `department`。

##### 执行步骤

1. 发送 POST 请求，传入完整参数。
2. 验证返回结构和字段。

##### 请求参数

```json
{
    "name": "ent_quota",
    "type": "department",
    "quota_plan": {
        "unlimited": false,
        "quota": 1000000,
        "unit": "total_token",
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
| name | "ent_quota" | Equals |
| quota_plan.unlimited | false | Equals |
| quota_plan.quota | 1000000 | Equals |
| quota_plan.unit | "total_token" | Equals |
| quota_plan.reset_period | "monthly" | Equals |
| quota_plan.balance | 不存在 | NotExists |

---

#### 6.4.3 E-1-003：缺少 name（必填校验）

##### 设计思路

验证 `name` 为必填字段。

##### 前提数据准备

无

##### 执行步骤

1. 发送 POST 请求，Body 中缺少 `name`。
2. 验证返回错误码。

##### 请求参数

```json
{
    "type": "department"
}
```

##### 预期返回结果

**ErrNum**：422  
**ErrMsg**：包含 "name" 的错误信息  
**Data**：null

---

#### 6.4.4 E-1-004：缺少 type（必填校验）

##### 设计思路

验证 `type` 为必填字段。

##### 前提数据准备

无

##### 执行步骤

1. 发送 POST 请求，Body 中缺少 `type`。
2. 验证返回错误码。

##### 请求参数

```json
{
    "name": "ent_notype"
}
```

##### 预期返回结果

**ErrNum**：422  
**ErrMsg**：包含 "type" 的错误信息  
**Data**：null

---

#### 6.4.5 E-1-005：type 不存在（异常参数）

##### 设计思路

验证 `type` 必须引用已定义的 Entity-Type。

##### 前提数据准备

无

##### 执行步骤

1. 发送 POST 请求，`type` 为不存在的类型。
2. 验证返回错误码。

##### 请求参数

```json
{
    "name": "ent_bad_type",
    "type": "not_exist"
}
```

##### 预期返回结果

**ErrNum**：404 或 422  
**ErrMsg**：类型不存在的错误信息  
**Data**：null

---

#### 6.4.6 E-1-006：重复 name（业务规则）

##### 设计思路

验证 `name` 全局唯一。

##### 前提数据准备

已创建 `ent_dup`。

##### 执行步骤

1. 发送 POST 请求，使用重复的 `name`。
2. 验证返回错误码。

##### 请求参数

```json
{
    "name": "ent_dup",
    "type": "department"
}
```

##### 预期返回结果

**ErrNum**：555 或 556  
**ErrMsg**：名称已存在的错误信息  
**Data**：null

---

#### 6.4.7 E-1-007：创建层级 Entity（合法 parent）

##### 设计思路

验证父 Entity 的 Entity-Type level 小于子 Entity 的 level 时，创建成功。

##### 前提数据准备

已创建 Entity-Type `department`(level=1)、`team`(level=2)，以及父 Entity。

##### 执行步骤

1. 发送 POST 请求，传入合法的 `parent_id`。
2. 验证返回的 `parent_id` 与输入一致。

##### 请求参数

```json
{
    "name": "ent_team",
    "type": "team",
    "parent_id": "<parent_id>"
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| name | "ent_team" | Equals |
| type | "team" | Equals |
| parent_id | "<parent_id>" | Equals |

---

#### 6.4.8 E-1-008：创建层级 Entity（非法 parent level）

##### 设计思路

验证父 Entity 的 Entity-Type level 不满足约束时返回错误。

##### 前提数据准备

已创建 level 较高子类型与 level 较低父类型（如 `department` level=1 的父 Entity 与 `team` level=2 的父 Entity）。

##### 执行步骤

1. 发送 POST 请求，将 `department` 类型 Entity 的 `parent_id` 指向 `team` 类型 Entity。
2. 验证返回错误码。

##### 请求参数

```json
{
    "name": "ent_bad_parent",
    "type": "department",
    "parent_id": "<team_entity_id>"
}
```

##### 预期返回结果

**ErrNum**：422  
**ErrMsg**：父节点层级非法的错误信息  
**Data**：null

---

#### 6.4.9 E-1-009：type 格式非法（含大写）

##### 设计思路

验证 `type` 必须是已存在的 EntityTypeName（小写等格式约束）。

##### 前提数据准备

无

##### 执行步骤

1. 发送 POST 请求，`type` 包含大写字母。
2. 验证返回错误码。

##### 请求参数

```json
{
    "name": "ent_bad_type_fmt",
    "type": "BadType"
}
```

##### 预期返回结果

**ErrNum**：422  
**ErrMsg**：包含 type 非法或类型不存在的错误信息  
**Data**：null

---

#### 6.4.10 E-1-010：Entity name 包含首尾空白（合法性条件）

##### 设计思路

验证 `name` 不能有首尾空白字符。

##### 前提数据准备

无

##### 执行步骤

1. 发送 POST 请求，`name` 包含首尾空格。
2. 验证返回错误码。

##### 请求参数

```json
{
    "name": " badname ",
    "type": "department"
}
```

##### 预期返回结果

**ErrNum**：422  
**ErrMsg**：包含 name 非法的错误信息  
**Data**：null

---

#### 6.4.11 E-1-011：创建 Entity 并指定 RMB 配额（正常参数）

##### 设计思路

验证 Entity 创建时可指定 `quota_plan.unit=RMB` 与小数配额，返回结构正确。

##### 前提数据准备

已创建 Entity-Type `department`。

##### 执行步骤

1. 发送 POST 请求，`quota_plan.unit=RMB`、`quota=5555.5555`。
2. 验证返回 `quota_plan.unit=RMB`、`quota=5555.5555`、`quota_plan.balance` 不存在。
3. 调用 quota-plan 接口，验证 `balance.remaining=5555.5555`、`balance.used=0`。

##### 请求参数

```json
{
    "name": "ent_rmb_quota",
    "type": "department",
    "quota_plan": {
        "unlimited": false,
        "quota": 5555.5555,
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
| name | "ent_rmb_quota" | Equals |
| quota_plan.unit | "RMB" | Equals |
| quota_plan.quota | 5555.5555 | Equals |
| quota_plan.balance | 不存在 | NotExists |

#### 6.4.12 E-1-101：自动生成 ID 格式为 entity-N（返回数据）

##### 设计思路

验证未显式传入 `id` 时，系统从 `entity_id_seq` 序列表分配序号并返回 `entity-{seq}` 格式的 ID（issue #132）。

##### 前提数据准备

已创建 Entity-Type `department`。

##### 执行步骤

1. 发送 POST 请求到 `/open-api/v1/entities`，Body 中只含 `name`、`type`。
2. 验证返回 `id` 以 `entity-` 为前缀，后缀为正整数。

##### 请求参数

```json
{
    "name": "ent_auto_id",
    "type": "department"
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| id | 以 "entity-" 前缀、后缀为正整数 | Matches/GreaterThan(0) |

> 说明：并发分配的正确性由 DAO 层单元测试 `TestTEntityIDSeqAllocate_Concurrent`（50 goroutine）覆盖；集成测试环境为 SQLite 文件库，多连接并发写会触发 busy 等待，故此处不启用并发 HTTP 用例。

#### 6.4.13 E-1-102：连续创建 Entity ID 单调递增（业务规则）

##### 设计思路

验证序列表分配的 ID 严格单调递增，不会因删除或其他用例执行而复用旧序号。

##### 前提数据准备

已创建 Entity-Type `department`。

##### 执行步骤

1. 串行创建 5 个 Entity（每次仅传 `name`、`type`）。
2. 记录每次返回的 `id`，解析序号并断言严格递增。

##### 请求参数

```json
{
    "name": "ent_seq_<i>",
    "type": "department"
}
```

##### 预期返回结果

**ErrNum**：200（5 次均成功）

**断言**：5 个 ID 序号 `seq_i` 满足 `seq_1 < seq_2 < ... < seq_5`（GreaterThan 逐次比较）。

#### 6.4.14 E-1-027：创建 Entity 省略 allow_models 默认 `["*"]`（契约钉死）

##### 设计思路

钉死 api-define `entities.md` §2.1 的默认值契约：创建请求省略 `allow_models` 时，创建响应与 GET 回读的 `allow_models` 均必须为 `["*"]`（允许访问所有模型），`block_models` 默认为 `[]`。修复前实现两通道均返回 `[]`（issue #202，`FAILED_PRODUCT: default allow_models=[] want [*]`）；本用例对修复具备回归效力——仅回滚 `storage/rdb/entity/entity.go` 的默认值修复而保留本用例，必失败。

##### 前提数据准备

已创建 Entity-Type `department`。

##### 执行步骤

1. POST `/open-api/v1/entities`，body 仅含 `name`、`type`（省略 `allow_models`）。
2. 断言创建响应 `allow_models == ["*"]`、`block_models == []`。
3. GET `/open-api/v1/entities/{id}` 回读，断言与创建响应一致。

##### 请求参数

```json
{
    "name": "ent_default_models",
    "type": "department"
}
```

##### 预期返回结果

**ErrNum**：200

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| allow_models | `["*"]` | Equals（创建响应与 GET 回读双通道） |
| block_models | `[]` | Equals |

#### 6.4.15 E-1-028：创建 Entity 显式指定 allow_models 原样回读（正常参数）

##### 设计思路

防默认回填误伤：显式传入非空 `allow_models` 时必须原样持久化与回读，不得被默认值逻辑覆盖。

##### 前提数据准备

已创建 Entity-Type `department`。

##### 执行步骤

1. POST `/open-api/v1/entities`，body 显式携带 `allow_models: ["gpt-4"]`。
2. 断言创建响应 `allow_models == ["gpt-4"]`。
3. GET `/open-api/v1/entities/{id}` 回读，断言一致。

##### 请求参数

```json
{
    "name": "ent_explicit_models",
    "type": "department",
    "allow_models": ["gpt-4"]
}
```

##### 预期返回结果

**ErrNum**：200

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| allow_models | `["gpt-4"]` | Equals（创建响应与 GET 回读双通道） |

---

#### 6.4.16 E-1-029 ~ E-1-033：Entity RMB 配额小数位边界（issue #293）

##### 设计思路

与 AK-1-013 ~ AK-1-017 同源：`unit=RMB` 时 `quota` 小数位按十进制表示统计，上限 8 位。
修复前 `0.28`、`600.1234` 会被 `v*1e8` 缩放判据误判为「超过 8 位小数」（422）。

##### 执行步骤与预期

| TC | 请求 `quota` | 预期 ErrNum | 预期数据 |
|----|--------------|-------------|----------|
| E-1-029 | `0.28` | 200 | `quota_plan.quota` 与 `balance.remaining` = 0.28（误差 ≤ 1e-8），`used=0` |
| E-1-030 | `600.1234` | 200 | 回读与写入一致（误差 ≤ 1e-8） |
| E-1-031 | `1000.12345678` | 200 | 回读与写入一致（误差 ≤ 1e-8） |
| E-1-032 | `100.123456789` | 422 | `ErrMsg` 含 `decimal places` |
| E-1-033 | `90000000.00000001` | 422 | `ErrMsg` 含 `must be <=` |

正例经 `POST /open-api/v1/entities` 创建后，用 `GET /open-api/v1/entities/{id}/quota-plan` 回读校验；
用例删除所创建的 Entity。

---

## 7. 查询 Entity 列表

### 7.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | Entity |
| 接口名称 | 查询 Entity 列表 |
| 方法 | GET |
| 路径 | `/open-api/v1/entities` |
| 说明 | 无参返回全部匹配记录或显式分页查询 Entity 列表，quota_plan 含 balance |

### 7.2 接口参数说明

#### 7.2.1 请求参数

##### Query 参数

| 参数名 | 类型 | 必填 | 说明 |
|--------|------|------|------|
| page | int | N | 未传分页参数时返回全部匹配记录；显式分页时默认 1，`<=0` 按 1 clamp（不 422） |
| page_size | int | N | 未传分页参数时为 `total`（空集 0）；显式分页时默认 20，`<1` 按 20，`>100` 按 100 clamp（不 422） |
| id | string | N | 按 Entity ID 过滤（`entity_id` 精确） |
| name | string | N | 按 Entity 名称**精确**过滤（`name = ?`，非子串模糊） |
| type | string | N | 按类型过滤（空串忽略） |
| parent_id | string | N | 按父 Entity 过滤（空串忽略） |
| quota_plan_id | int64 | N | 按配额计划 ID 过滤 |
| route_rules_id | int64 | N | 按路由规则 ID 过滤 |

> 分页判定依据原始 query 值：仅当 `page` 与 `page_size` 原始值均为空串（含未传）时才走无参全量；任一个非空即进入显式分页。

#### 7.2.2 返回数据字段

| 参数名 | 类型 | 说明 |
|--------|------|------|
| list | []Entity | Entity 列表（关联对象批量加载，空集合为 `[]` 非 null） |
| pagination | object | 分页信息 |
| pagination.page | int | 当前页码（无参固定 1） |
| pagination.page_size | int | 每页条数（无参为 `total`，空集 0） |
| pagination.total | int | 满足本次过滤条件的总条数（显式分页由服务端 `COUNT(*)` 统计，与分页无关） |

**list 对象字段说明**

| 参数名 | 类型 | 说明 |
|--------|------|------|
| id | string | Entity 唯一标识 |
| name | string | Entity 名称 |
| description | string | Entity 描述 |
| type | string | Entity 类型 |
| parent_id | string | 父 Entity ID |
| allow_models | []string | 允许访问的模型白名单 |
| block_models | []string | 禁止访问的模型黑名单 |
| quota_plan | object | 配额计划（包含实时 `balance`：无限配额为 sentinel `used=0, remaining=100000000`） |
| rate_limit_policy | object | 限流策略 |
| route_rules | object | 路由规则 |
| create_time | int64 | 创建时间 |
| update_time | int64 | 更新时间 |

> 内部字段（`quota_plan_id`、`rate_limit_policy_id`、`route_rules_id`、`inner_id`）在 `EntityParam` 上均为 `json:"-"` 或不输出，不应出现在响应元素 JSON 中。

### 7.3 测试场景总览

| 编号 | 场景 | 测试类型 | 简要说明 |
|------|------|---------|---------|
| E-2-001 | Entity 列表分页 | 正常参数 | 返回 {list, pagination}，`quota_plan` 含 `balance` 对象 |
| E-2-002 | 按 type 过滤 | 正常参数 | 仅返回指定类型（既有无参调用走全量模式） |
| E-2-003 | 分页参数边界 | 边界值 | page=1&page_size=1 |
| E-2-004 | 无分页参数时返回全部匹配记录（补登既有） | 契约回归 | 无参请求 `page=1, page_size=total`，`list` 长度等于 `total` |
| E-2-005 | 过滤 + 无分页参数返回全部匹配（补登既有） | 契约回归 | 带精确 `name` 过滤且无分页参数时 `total=1` |
| E-2-006 | 无参模式不受 20 条上限截断（补登既有） | 契约回归 | 超 20 条数据无参全量返回；显式 `page=2&page_size=10` 仍正常分页 |
| E-2-007 | 显式分页的 clamp 语义保持（补登既有） | 边界值 | `page_size=500`→100，`page=-1`→1，均 200 不返回 422 |
| E-2-008 | 空集合的分页元数据（补登既有） | 边界值 | 未使用的 `type` 查询 `total=0, page_size=0, len(list)=0` |
| E-2-009 | 显式分页 `total` 跨页一致与组合过滤（COUNT(*) 口径） | 过滤/分页矩阵 | 独立 type 下跨 3 页 total 恒等且 ID 并集精确；组合 `id`/精确 `name`/`parent_id` 过滤计数准确（性能优化） |
| E-2-010 | 列表批量预加载字段与实时 balance 及详情一致 | 响应契约一致性 | 有限/无限配额 Entity 列表与详情嵌套对象一致，`quota_plan.balance` 存在且口径正确，无内部外键字段泄漏 |
| E-2-011 | 无参全量与空串/混合分页参数边界契约 | 分页契约矩阵 | 超 20 条无参全量、`page=&page_size=` 全量、`page=2&page_size=` 触发显式分页默认 20（锁定 OptionalPagination 边界） |
| E-2-012 | 列表查询 SQL 常数级与无二次全量拉取性能锁 | 性能回归锁 | 独立实例 `sql_access` 指标断言每次显式分页仅 1 分页 SELECT + 1 COUNT(*) + 关联各 ≤1 条 IN、0 单查，无参全量不发 COUNT(*)（无墙钟断言） |

### 7.4 测试场景详细设计

#### 7.4.1 E-2-001：Entity 列表分页（正常参数）

##### 设计思路

验证列表接口返回分页结构，元素字段完整。

##### 前提数据准备

已创建 Entity。

##### 执行步骤

1. 发送 GET 请求到 `/open-api/v1/entities`。
2. 验证返回结构和字段。

##### 请求参数

```
page=1&page_size=10
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| list | 数组 | IsArray |
| list[0].id | 非空字符串 | NotEmpty |
| list[0].quota_plan | 非空对象 | IsObject |
| list[0].quota_plan.balance | 对象（含 used/remaining） | IsObject |
| pagination.page | 1 | Equals |
| pagination.page_size | 10 | Equals |
| pagination.total | ≥ 1 | Gte |

---

#### 7.4.2 E-2-002：按 type 过滤（正常参数）

##### 设计思路

验证按 `type` 过滤后，列表中仅返回指定类型的 Entity。

##### 前提数据准备

已创建不同类型的 Entity。

##### 执行步骤

1. 发送 GET 请求，`type=department`。
2. 验证列表中所有元素的 `type` 均为 `department`。

##### 请求参数

```
type=department
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| list | 数组 | IsArray |
| list[*].type | 全部为 "department" | Equals |

---

#### 7.4.3 E-2-003：分页参数边界（边界值）

##### 设计思路

验证分页参数边界，`page_size=1` 时返回单条记录。

##### 前提数据准备

已创建至少 2 个 Entity。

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

#### 7.4.4 E-2-004：无分页参数时返回全部匹配记录（补登既有，2026-11-04 修订）

##### 设计思路

锁定 `/entities` 的「无参返回全部匹配记录」契约（不被 #303 默认 20 条截断），元数据自洽。

##### 前提数据准备

`TestEntity_List` 基线 fixture 已创建 2 个同 `type` 的 Entity。

##### 执行步骤

1. 调用 `GET /open-api/v1/entities` 不带任何 Query 参数。

##### 请求参数

无 Query 参数。

##### 预期返回结果

- **ErrNum=200**；`AssertPagination(t, resp, 1, 2, 2)`（`page=1, page_size=total, total=2`）；`list` 长度等于 `pagination.total` 且等于 `page_size`。

---

#### 7.4.5 E-2-005：过滤 + 无分页参数返回全部匹配（补登既有）

##### 设计思路

验证无参全量与 `name` 精确过滤可同时生效。

##### 前提数据准备

同 `E-2-004`（其中 `ent1` 为已创建的 Entity 全名）。

##### 执行步骤

1. 请求 `GET /open-api/v1/entities?name=<ent1>`（不传分页参数）。

##### 请求参数

`{"name":"<ent1>"}`。

##### 预期返回结果

- **ErrNum=200**；`AssertPagination(t, resp, 1, 1, 1)`；`list` 长度为 1（`name` 精确匹配）。

---

#### 7.4.6 E-2-006：无参模式不受 20 条上限截断（补登既有）

##### 设计思路

构造超过 20 条的数据量证明无参全量不截断，同时验证显式分页参数仍正常生效。

##### 前提数据准备

额外创建 25 个 Entity（`t.Cleanup` 逐个清理），加上基线使总量远超 20。

##### 执行步骤

1. 请求 `GET /open-api/v1/entities`（无参）。
2. 请求 `GET /open-api/v1/entities?page=2&page_size=10`。

##### 请求参数

步骤 1 无参；步骤 2 `{"page":"2","page_size":"10"}`。

##### 预期返回结果

- 步骤 1：**ErrNum=200**；`total >= 25`（原文断言 `Gte extra`），`len(list) == total` 且 `page_size == total`（未被 20 截断）。
- 步骤 2：**ErrNum=200**；`AssertPagination(t, resp, 2, 10, total)`，`list` 长度为 10。

---

#### 7.4.7 E-2-007：显式分页的 clamp 语义保持（补登既有）

##### 设计思路

验证 `/entities` 属于分页 clamp 接口而非 `/api-keys` 式 422 接口，非法分页值按 `ResolvePagination` 收敛。

##### 前提数据准备

同基线 2 条数据。

##### 执行步骤

1. 请求 `page_size=500`（不传 `page`）。
2. 请求 `page=-1`（不传 `page_size`）。

##### 请求参数

`{"page_size":"500"}`、`{"page":"-1"}`。

##### 预期返回结果

- 两次均 **ErrNum=200**（不返回 422）：
  - 步骤 1：`page=1, page_size=100`（上限 100）；
  - 步骤 2：`page=1, page_size=20`（非正 `page` 回落 1，未传 `page_size` 默认 20）。

---

#### 7.4.8 E-2-008：空集合的分页元数据（补登既有）

##### 设计思路

空结果集返回 `list=[]`、`total=0` 且 `page_size=0`（无参模式空集合特殊值）。

##### 前提数据准备

创建一个不包含任何 Entity 的全新 Entity-Type（`emptyType`，`t.Cleanup` 清理）。

##### 执行步骤

1. 请求 `GET /open-api/v1/entities?type=<emptyType>`（不传分页参数）。

##### 请求参数

`{"type":"<emptyType>"}`。

##### 预期返回结果

- **ErrNum=200**；`AssertPagination(t, resp, 1, 0, 0)`（`page=1, page_size=0, total=0`），`list` 长度为 0。

---

#### 7.4.9 E-2-009：显式分页 `total` 跨页一致与组合过滤（COUNT(*) 口径，性能优化）

##### 设计思路

`CountEntityList` 取代全量 `FetchEntityList` 后，必须保证「`COUNT(*)` 的 WHERE 条件与分页列表 SELECT 完全一致」（两者共用 storage `entityFilterToParam` 转换）。用 `type=<独立type>` 天然隔离其他 fixture，直接精确断言 `total` 数值而不需要交集计算。集合断言统一用 `ElementsMatch`（skill 家族 11 / 反面模式 #4）；`parent_id` 构造跨 level 类型父子（`create.go` 要求 `parentType.Level < childLevel`）。

##### 前提数据准备

1. 创建独立 Entity-Type `tMain`（level=1）、父类型 `tP`（level=1）、子类型 `tC`（level=2）；`t.Cleanup` 先删全部子/父/实体、再删 3 个类型。
2. 在 `tMain` 下创建 23 个平级 Entity（`i=0..22`，`name` 用 `testutil.UniqueEntityName()` 生成并记录，带合法字符）。
3. 用 `tP` 创建父 `P1`、`P2`，用 `tC` 分别在 `P1` 下创建 3 个子（`cP1[0..2]`，传 `parent_id=P1`）、`P2` 下创建 1 个子（传 `parent_id=P2`）。

##### 执行步骤

1. 请求 `type=<tMain>&page_size=10` 的 `page=1/2/3`，收集各页 `id` 与 `total`。
2. 请求 `type=<tMain>&id=<ids[7]>`（显式分页 `page_size=20`）。
3. 请求 `type=<tMain>&name=<names[3]>`（精确全名）与 `type=<tMain>&name=<names[3]去掉末尾2字符>`（名称子串）。
4. 请求 `type=<tC>&parent_id=<P1>&page_size=2` 的 `page=1/2`。
5. 请求 `type=<tC>&parent_id=<P2>`（无参过滤全量）对比 `P1`/`P2` 子节点隔离性。

##### 请求参数

各步骤的 Query map（通过 `url.QueryEscape` 或直接 ASCII `testutil.UniqueEntityName` 保证无空格转义问题——Entity 名称本身就只允许 ASCII 安全字符）。

##### 预期返回结果

- 全部 **ErrNum=200**，返回顶层均为 `{list, pagination}`。
- 步骤 1：3 页 `total` 均恒为 **23**，`len(list)` 依次 **10、10、3**，三页 23 个 ID 两两不重复且与 23 个创建 ID `ElementsMatch` 精确相等。
- 步骤 2：`total=1, len(list)=1`，元素 `id` 等于 `ids[7]`。
- 步骤 3：全名查询 `total=1, len(list)=1`（`name` 等于 `names[3]`）；子串查询 **`total=0, len(list)=0`**（锁定 `name` 精确等值语义未被改成模糊 LIKE）。
- 步骤 4：两页 `total` 均 **3**，`len(list)` 依次 **2、1**，两页合并 ID 与 `cP1` 3 个子 ID `ElementsMatch`（不含 `P2` 的子节点）。
- 步骤 5：`total=1, len(list)=1`，元素为 `P2` 的那 1 个子节点（无参过滤路径 `total=len(list)` 且精确过滤正确）。

---

#### 7.4.10 E-2-010：列表批量预加载字段与实时 balance 及详情一致（响应契约一致性）

##### 设计思路

批量预加载改用 `Fetch*ByIDs` 后，最容易回归的是嵌套字段/默认值形态与详情不一致、`quota_plan.balance` 丢失或内部外键字段外泄。对照 `entities.md` §2.2（本次已更正 `balance` 契约）逐项比对列表元素与详情接口返回的嵌套对象（skill 家族 8/12）。有限配额初始未消费时 `used=0, remaining=quota`，无限配额为 sentinel `used=0, remaining=100000000`（与详情完全一致即可）。

##### 前提数据准备

独立 Entity-Type `tFull`（level=1，同组清理），创建 2 个 Entity：
- **Key A（Entity A）**：`quota_plan={"unlimited":false,"quota":50000,"unit":"total_token","reset_period":"monthly","pass_when_no_enough_quota":true}`，`rate_limit_policy={"enabled":true,"rules":{"tpm":[{"name":"tpm_e1","model":"*","window_minutes":1,"max_tokens":5000,"step_minutes":1}],"rpm":[]}}`，`route_rules={"enabled":true,"rules":[{"name":"er-a","cond":"default_t()","targets":[{"cluster_name":"c-ent-a","weight":100}]}]}`，`description` 非空。
- **Entity B**：最小创建（只传 `name`/`type`，使用默认无限配额计划等默认值），`description` 用 PATCH 改为含特定文本以验证读字段（可选直接 PUT 或保持默认）。

##### 执行步骤

1. 请求 `GET /open-api/v1/entities?type=<tFull>&page=1&page_size=20`。
2. 分别请求 Entity A、B 的详情 `GET /open-api/v1/entities/{id}`。
3. 对比列表元素与详情 `quota_plan`、`rate_limit_policy`、`route_rules` 深度相等，并检查内部字段不外泄。

##### 请求参数

列表 `{"type":"<tFull>","page":"1","page_size":"20"}`；详情 URI 为对应 `id`。

##### 预期返回结果

- 列表与详情均 **ErrNum=200**，`total=2`、`len(list)=2`。
- Entity A、B 在列表中的 `quota_plan` / `rate_limit_policy` / `route_rules` 与各自详情对应字段 `assert.Equal`（反序列化 map 深度相等）完全相等。
- A、B 的 `quota_plan.balance` 均存在且为 map 对象（含数值键 `used`、`remaining`），与详情 `balance` 值相等（A 初始 `used=0, remaining=50000` 量级，具体以详情值为准）。A 的 `route_rules.enabled=true` 且规则名 `er-a`（非默认占位对象）。
- 每个列表元素 JSON map 中**不包含** `"quota_plan_id"`、`"rate_limit_policy_id"`、`"route_rules_id"`、`"inner_id"` 键（内部外键/自增字段不外泄，`json:"-"` 契约）。

---

#### 7.4.11 E-2-011：无参全量与空串/混合分页参数边界契约（分页契约矩阵）

##### 设计思路

锁定 `OptionalPagination` 以原始 query 值判定的边界语义，防止性能优化改动 `list.go` 分页分支时破坏细节行为。重点验证「`page=2` 非空但 `page_size` 为空串」会触发显式分页（因为两者不全为空），且 `page_size` 空串绑定成 0 后由 `ResolvePagination` 回落默认 20。

##### 前提数据准备

独立 Entity-Type `tPg`（level=1，同组清理），在其下创建 **25 个** Entity（`i=0..24`）。

##### 执行步骤

1. 请求 `?type=<tPg>`（无 `page`/`page_size`）。
2. 请求 `?type=<tPg>&page=&page_size=`（两者均为空串）。
3. 请求 `?type=<tPg>&page=2&page_size=`（`page` 非空、`page_size` 空串）。
4. 请求 `?type=<tPg>&page_size=5`（只传 `page_size`，`page` 未传视为空）。

> **本用例抓出并已修复的真实产品缺陷（2026-12-29 Phase 7）**：原 `entity/list.go`（及同族 `entity_type/list.go`）在 `OptionalPagination` 返回 `paginated=false` 时未清空 `filter.Page`/`filter.PageSize`，而 `?page=` 会被 `BindForm` 绑定为非 nil 的 `*int(0)`，导致 storage 拼出 `LIMIT 0,0` 返回空列表（违反代码注释与 `entities.md`「空串参数按未传处理」合同）。Phase 7 按合同修复两处 `else` 分支清空指针（skill 家族 2 同族接口对齐），本用例步骤 2 锁定修复后的合同行为（不按缺陷写断言）。

##### 请求参数

注意：`testutil.Client.Get` 原样拼接 query 值，空串值直接写 `""` 即可（`page=&page_size=` 格式合法），无需特殊转义。

##### 预期返回结果

- 全部 **ErrNum=200**：
  - 步骤 1：`page=1, page_size=25, total=25`，`len(list)=25`（全量不截断）。
  - 步骤 2：`page=1, page_size=25, total=25`，`len(list)=25`（空串与未传等价）。
  - 步骤 3：`page=2, page_size=20, total=25`，`len(list)=5`（因 `page` 非空进入显式分页，`page_size` 空串按默认 20；与步骤 1 的 25 个 ID 合并比较——步骤 1 25 个 ID 集合等于步骤 3 第 1 页（再补查 `page=1` 得其余 20 个）+ 步骤 3 的 5 个 ID `ElementsMatch`）。
  - 步骤 4：只传 `page_size` 非空同样进入显式分页，`page=1, page_size=5, total=25`，`len(list)=5`。

---

#### 7.4.12 E-2-012：列表查询 SQL 常数级与无二次全量拉取性能锁（性能回归锁）

##### 设计思路

用监控端口 Prometheus `sql_access` 计数差值锁死优化目标，**不写墙钟耗时阈值**。fixture 设计为**所有 25 个 Entity 的 3 类外键全部非空**，保证无论当前页 `page_size=1` 还是 `20`，页内每一行都一定有全部 3 类外键，从而关联批量 `IN` 查询次数精确可预期（消除 #337 中页内碰巧命中无外键行的分支抖动）。同时精确区分：① 单查模板（`WHERE (id=?)`）必须为 0 增量；② 批量 `IN` 模板各增量为 K。

##### 前提数据准备

1. 新建独立测试函数（如 `TestEntityListSQLPerfCounts`，放 `tests/entity/list/perf_count_test.go`），用 `testutil.StartServerWithMonitorAuto("")` 自建带监控端口的独立实例 `smPerf`（记录并在 `t.Cleanup` 恢复旧 `testutil.GetClient().BaseURL`，请求用指向 `smPerf.ServerURL` 的局部 client）。支持 SQLite 与 MySQL（`AIAPI_MYSQL_DSN`）。
2. 通过局部 client `POST /entity-types`（`level=1`）与 `POST /entities` 创建 25 个 Entity，每个都显式携带：
   - `quota_plan={"unlimited":false,"quota":10000,"unit":"total_token","reset_period":"never"}`；
   - `rate_limit_policy={"enabled":true,"rules":{"tpm":[{"name":"tpm_e","model":"*","window_minutes":1,"max_tokens":1000,"step_minutes":1}],"rpm":[]}}`；
   - `route_rules={"enabled":true,"rules":[{"name":"r-e","cond":"default_t()","targets":[{"cluster_name":"cluster-e","weight":100}]}]}`。
   先预热 1 次列表请求排除连接池冷启动。

##### 执行步骤

1. 写辅助函数抓取 `http://<MonitorURL>/monitor/metrics`，从 `sql_access{...}` 行提取 `sql` 标签（转小写）并按类汇总：
   - `entPageSelect`：含 `from entities` 且不含 `count(*)` 的行计数；
   - `entCount`：含 `from entities` 且含 `count(*)` 的行计数；
   - 对 `quota_plans`、`rate_limit_policies`、`route_rules` 三张表分别统计：含 `in(` 的 `*InSelect` 行计数，以及含 `where (id=?)`（或归一化后等价主键等值单查特征，实施时先打印一次样本 `sql` 标签确认格式）且不含 `in(` 的 `*SingleSelect` 行计数。
2. 显式分页窗口：连续发 K=5 次 `?page=1&page_size=20`（不带 `type` 或带固定 `type` 均可，独立实例本组数据独占）前后各抓一次指标算增量；同样测 K=5 次 `page=1&page_size=1` 算另一组增量。
3. 无参全量窗口：连续发 K=5 次 `GET /entities`（**不传** `page`/`page_size`）前后算增量。

##### 请求参数

显式分页：`{"page":"1","page_size":"20"}` 与 `{"page":"1","page_size":"1"}`；无参全量：空 map。

##### 预期返回结果

- 每次请求均 **ErrNum=200**（`page_size=20` 时 `len(list)=20`、`page_size=1` 时 `len(list)=1`，无参时 `len(list)=25`）。
- **显式分页两组窗口（K=5）**：
  - `entPageSelect` 增量 = **5**（每次请求恰好 1 条分页 SELECT，没有第二次全量拉取！）；
  - `entCount` 增量 = **5**（每次请求恰好 1 条 `COUNT(*)`，由 `TEntityCount` 指标上报）；
  - 三张关联表的 `InSelect` 增量**各 = 5**（每请求每类关联恰好 1 条批量 `IN`）；
  - 三张关联表的 `SingleSelect`（`WHERE (id=?)` 单查模板）增量**各 = 0**（证明消除全部逐行单查 N+1）；
  - `page_size=20` 与 `page_size=1` 两组的全部计数增量**完全相等**（断言两个结构体 `assert.Equal`）。
- **无参全量窗口（K=5）**：
  - `entPageSelect` 增量 = **5**，`entCount` 增量 = **0**（无参全量路径不额外发 `COUNT(*)`）；
  - 三张关联表 `InSelect` 增量各 = **5**（25 个 ID 不足 500 分块阈值，一次批量 `IN` 拿全部），`SingleSelect` 增量各 = **0**。

---

## 8. 查询单个 Entity

### 8.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | Entity |
| 接口名称 | 查询单个 Entity |
| 方法 | GET |
| 路径 | `/open-api/v1/entities/{id}` |
| 说明 | 按 Entity ID 查询单个 Entity |

### 8.2 接口参数说明

#### 8.2.1 请求参数

##### URI 参数

| 参数名 | 类型 | 必填 | 说明 |
|--------|------|------|------|
| id | string | Y | Entity 标识 |

#### 8.2.2 返回数据字段

同 6.2.2，`quota_plan` 不含 `balance`。

### 8.3 测试场景总览

| 编号 | 场景 | 测试类型 | 简要说明 |
|------|------|---------|---------|
| E-3-001 | 查询单个 Entity | 正常参数 | 字段完整，不含 balance |
| E-3-002 | 查询不存在的 Entity | 异常参数 | 验证 ErrNum=404 |

### 8.4 测试场景详细设计

#### 8.4.1 E-3-001：查询单个 Entity（正常参数）

##### 设计思路

验证按 ID 查询 Entity 的基本功能。

##### 前提数据准备

已创建 Entity。

##### 执行步骤

1. 发送 GET 请求到 `/open-api/v1/entities/{id}`。
2. 验证返回字段完整且 `quota_plan` 不含 `balance`。

##### 请求参数

URI：`id`

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| id | 非空字符串 | NotEmpty |
| name | 非空字符串 | NotEmpty |
| quota_plan | 非空对象 | IsObject |
| quota_plan.balance | 不存在 | NotExists |

---

#### 8.4.2 E-3-002：查询不存在的 Entity（异常参数）

##### 设计思路

验证查询不存在的 ID 时返回 404。

##### 前提数据准备

无

##### 执行步骤

1. 发送 GET 请求到 `/open-api/v1/entities/non_existent_id`。
2. 验证返回错误码。

##### 请求参数

URI：`non_existent_id`

##### 预期返回结果

**ErrNum**：404  
**ErrMsg**：Entity 不存在的错误信息  
**Data**：null

---

## 9. 全量更新 Entity

### 9.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | Entity |
| 接口名称 | 全量更新 Entity |
| 方法 | PUT |
| 路径 | `/open-api/v1/entities/{id}` |
| 说明 | 全量更新 Entity，`type` 不可修改 |

### 9.2 接口参数说明

#### 9.2.1 请求参数

##### URI 参数

| 参数名 | 类型 | 必填 | 说明 |
|--------|------|------|------|
| id | string | Y | Entity 标识 |

##### Body 参数

同创建接口。

#### 9.2.2 返回数据字段

同创建接口。

### 9.3 测试场景总览

| 编号 | 场景 | 测试类型 | 简要说明 |
|------|------|---------|---------|
| E-4-001 | 全量更新 Entity name | 正常参数 | name 更新，其余不变 |
| E-4-002 | 全量更新后查询一致性 | 返回数据 | PUT 后立即 GET，验证数据一致 |
| E-4-003 | 全量更新冲突 name | 业务规则 | 验证名称唯一约束 |
| E-4-004 | 全量更新修改 type | 业务规则 | type 不可修改 |
| E-4-005 | 全量更新非法 name（含首尾空白） | 合法性条件 | 验证 ErrNum=422 |

### 9.4 测试场景详细设计

#### 9.4.1 E-4-001：全量更新 Entity name（正常参数）

##### 设计思路

验证全量更新 `name` 成功，其余字段保持不变。

##### 前提数据准备

已创建 Entity。

##### 执行步骤

1. 发送 PUT 请求到 `/open-api/v1/entities/{id}`，传入完整 Body，`name` 改为新值。
2. 验证返回的 `name` 已更新，其余字段不变。

##### 请求参数

```json
{
    "name": "ent_updated",
    "type": "department",
    "allow_models": ["*"],
    "block_models": [],
    "quota_plan": {
        "unlimited": true
    },
    "rate_limit_policy": {
        "enabled": false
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
| name | "ent_updated" | Equals |
| type | 与原 Entity 一致 | Equals |
| quota_plan.unlimited | true | Equals |

---

#### 9.4.2 E-4-002：全量更新后查询一致性（返回数据）

##### 设计思路

验证 PUT 更新成功后，立即通过 GET 查询，返回数据与更新请求一致。

##### 前提数据准备

已创建 Entity。

##### 执行步骤

1. 发送 PUT 请求更新 Entity。
2. 发送 GET 请求查询该 Entity。
3. 对比两次返回的数据是否一致。

##### 请求参数

```json
{
    "name": "ent_consistency",
    "type": "department",
    "allow_models": ["gpt-4"],
    "block_models": [],
    "quota_plan": {
        "unlimited": true
    },
    "rate_limit_policy": {
        "enabled": false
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
| name | "ent_consistency" | Equals |
| allow_models | ["gpt-4"] | Equals |

---

#### 9.4.3 E-4-003：全量更新冲突 name（业务规则）

##### 设计思路

验证 `name` 全局唯一，更新为已存在的 name 时返回错误。

##### 前提数据准备

已创建两个 Entity：Entity1 和 Entity2。

##### 执行步骤

1. 发送 PUT 请求，用 Entity1 的 id 更新 name 为 Entity2 的 name。
2. 验证返回错误码。

##### 请求参数

```json
{
    "name": "<entity2_name>",
    "type": "<entity1_type>",
    "quota_plan": {
        "unlimited": true
    },
    "rate_limit_policy": {
        "enabled": false
    },
    "route_rules": {
        "enabled": false,
        "rules": []
    }
}
```

##### 预期返回结果

**ErrNum**：555、556 或 500  
**ErrMsg**：名称冲突的错误信息  
**Data**：null

---

#### 9.4.4 E-4-004：全量更新修改 type（业务规则）

##### 设计思路

验证 `type` 字段不可修改。

##### 前提数据准备

已创建 Entity，类型为 `department`。

##### 执行步骤

1. 发送 PUT 请求，尝试将 `type` 修改为其他类型。
2. 验证返回 `type` 保持原值或返回错误。

##### 请求参数

```json
{
    "name": "<entity_name>",
    "type": "team",
    "quota_plan": {
        "unlimited": true
    },
    "rate_limit_policy": {
        "enabled": false
    },
    "route_rules": {
        "enabled": false,
        "rules": []
    }
}
```

##### 预期返回结果

**ErrNum**：200（type 保持不变）或 422  
**ErrMsg**：success 或 type 不可修改的错误信息

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| type | 原类型 | Equals |

---

#### 9.4.5 E-4-005：全量更新非法 name（含首尾空白）

##### 设计思路

验证全量更新时 `name` 同样受 EntityName 合法性条件约束。

##### 前提数据准备

已创建 Entity。

##### 执行步骤

1. 发送 PUT 请求，`name` 包含首尾空格。
2. 验证返回错误码。

##### 请求参数

```json
{
    "name": " badname ",
    "type": "department",
    "quota_plan": {
        "unlimited": true
    },
    "rate_limit_policy": {
        "enabled": false
    },
    "route_rules": {
        "enabled": false,
        "rules": []
    }
}
```

##### 预期返回结果

**ErrNum**：422  
**ErrMsg**：包含 name 非法的错误信息  
**Data**：null

---

#### 9.4.6 E-4-006：全量更新 quota_plan 切换为 RMB（正常参数）

##### 设计思路

验证全量更新可将 Entity 的 `quota_plan.unit` 切换为 `RMB`，并按新的金额配额重置余额。

##### 前提数据准备

已创建 `unit=total_token` 的 Entity。

##### 执行步骤

1. 发送 PUT 请求，`quota_plan.unit=RMB`、`quota=1234.56`。
2. 验证返回 `quota_plan.unit=RMB`、`quota=1234.56`。
3. 调用 quota-plan 接口，验证 `balance.remaining=1234.56`、`balance.used=0`。

##### 请求参数

```json
{
    "name": "ent_rmb_update",
    "type": "department",
    "allow_models": ["*"],
    "block_models": [],
    "quota_plan": {
        "unlimited": false,
        "quota": 1234.56,
        "unit": "RMB",
        "reset_period": "monthly"
    },
    "rate_limit_policy": {
        "enabled": false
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
| quota_plan.quota | 1234.56 | Equals |
| quota_plan.balance | 不存在 | NotExists |

---

## 10. 部分更新 Entity

### 10.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | Entity |
| 接口名称 | 部分更新 Entity |
| 方法 | PATCH |
| 路径 | `/open-api/v1/entities/{id}` |
| 说明 | 部分更新 Entity 字段 |

### 10.2 接口参数说明

#### 10.2.1 请求参数

##### URI 参数

| 参数名 | 类型 | 必填 | 说明 |
|--------|------|------|------|
| id | string | Y | Entity 标识 |

##### Body 参数

同创建接口，仅传需修改字段。

#### 10.2.2 返回数据字段

同创建接口。

### 10.3 测试场景总览

| 编号 | 场景 | 测试类型 | 简要说明 |
|------|------|---------|---------|
| E-5-001 | 部分更新 allow_models | 正常参数 | allow_models 更新 |
| E-5-002 | 部分更新后查询一致性 | 返回数据 | PATCH 后立即 GET，验证数据一致 |
| E-5-003 | 部分更新非法 route_rules（规则名重复） | 合法性条件 | 验证 ErrNum=422 |
| E-5-004 | 部分更新 quota_plan 切换为 RMB | 正常参数 | unit 切换后余额同步重置 |
| E-5-005 | 部分更新非法 name（含空格 / 下划线开头） | 合法性条件 | 验证 ErrNum=422 |
| E-5-006 | 部分更新省略 allow_models/block_models 保持原值 | 契约钉死 | PATCH 省略 allow_models 时保持原值、block_models 正常更新（issue #152 回归） |
| E-5-007 | 部分更新仅改 name 时模型列表保持 | 契约钉死 | PATCH 仅改 name 时 allow_models 保持原值（issue #152 回归） |

### 10.4 测试场景详细设计

#### 10.4.1 E-5-001：部分更新 allow_models（正常参数）

##### 设计思路

验证部分更新 `allow_models` 成功，其余字段保持不变。

##### 前提数据准备

已创建 Entity。

##### 执行步骤

1. 发送 PATCH 请求到 `/open-api/v1/entities/{id}`。
2. 验证返回的 `allow_models` 已更新。

##### 请求参数

```json
{
    "allow_models": ["gpt-4"]
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| allow_models | ["gpt-4"] | Equals |
| type | 与原 Entity 一致 | Equals |

---

#### 10.4.2 E-5-002：部分更新后查询一致性（返回数据）

##### 设计思路

验证 PATCH 更新成功后，立即通过 GET 查询，返回数据与更新请求一致。

##### 前提数据准备

已创建 Entity。

##### 执行步骤

1. 发送 PATCH 请求更新 `block_models`。
2. 发送 GET 请求查询该 Entity。
3. 对比两次返回的 `block_models`。

##### 请求参数

```json
{
    "block_models": ["gpt-4-32k"]
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| block_models | ["gpt-4-32k"] | Equals |

---

#### 10.4.3 E-5-003：部分更新非法 route_rules（规则名重复）

##### 设计思路

验证部分更新 `route_rules` 时同样受 RouteRules 合法性条件约束。

##### 前提数据准备

已创建 Entity。

##### 执行步骤

1. 发送 PATCH 请求，`route_rules.rules` 包含同名规则。
2. 验证返回错误码。

##### 请求参数

```json
{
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

#### 10.4.4 E-5-004：部分更新 quota_plan 切换为 RMB（正常参数）

##### 设计思路

验证 PATCH 可单独修改 Entity 的 `quota_plan.unit` 与 `quota`，切换为金额型配额后余额同步重置。

##### 前提数据准备

已创建 `unit=total_token` 的 Entity。

##### 执行步骤

1. 发送 PATCH 请求，`quota_plan.unit=RMB`、`quota=777.7777`。
2. 验证返回 `quota_plan.unit=RMB`、`quota=777.7777`。
3. 调用 quota-plan 接口，验证 `balance.remaining=777.7777`、`balance.used=0`。

##### 请求参数

```json
{
    "quota_plan": {
        "unlimited": false,
        "quota": 777.7777,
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
| quota_plan.quota | 777.7777 | Equals |
| quota_plan.balance | 不存在 | NotExists |

---

#### 10.4.6 E-5-006：部分更新省略 allow_models/block_models 保持原值（契约钉死）

##### 设计思路

钉死 PATCH"仅传需修改字段"契约对 `allow_models`/`block_models` 的适用（entities.md §2.5，issue #152）：PATCH 省略 `allow_models` 时必须保留原值，不得被静默重置为 `[]`。Entity 处于配额与权限继承树的节点位置，两字段被清空会改变该节点及其子树的有效模型集（数据丢失 + 权限语义静默变更）。

##### 前提数据准备

已创建 Entity，显式指定 `allow_models=["model-a"]`、`block_models=["model-b"]`。

##### 执行步骤

1. POST 创建携带模型列表的 Entity。
2. PATCH 仅修改 `block_models=["model-c"]`，省略 `allow_models`。
3. GET 查询，验证 `block_models` 已更新为 `["model-c"]`，`allow_models` 保持原值 `["model-a"]`。

##### 预期返回结果

**ErrNum**：200  
**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| allow_models | ["model-a"] | Equals |
| block_models | ["model-c"] | Equals |

---

#### 10.4.7 E-5-007：部分更新仅改 name 时模型列表保持（契约钉死）

##### 设计思路

补充验证最常见局部更新场景（仅改名）：省略 `allow_models` 时保持原值，防止修复遗漏其他 PATCH 路径。

##### 前提数据准备

已创建 Entity，显式指定 `allow_models=["model-a","model-b"]`。

##### 执行步骤

1. PATCH 仅修改 `name` 为新的合法名称，省略 `allow_models`。
2. GET 查询，验证 `name` 已更新，`allow_models` 保持原值。

##### 预期返回结果

**ErrNum**：200  
**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| name | <新名称> | Equals |
| allow_models | ["model-a", "model-b"] | Equals |

---

## 11. 删除 Entity

### 11.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | Entity |
| 接口名称 | 删除 Entity |
| 方法 | DELETE |
| 路径 | `/open-api/v1/entities/{id}` |
| 说明 | 删除 Entity，有子节点或被挂载时禁止删除 |

### 11.2 接口参数说明

#### 11.2.1 请求参数

##### URI 参数

| 参数名 | 类型 | 必填 | 说明 |
|--------|------|------|------|
| id | string | Y | Entity 标识 |

#### 11.2.2 返回数据字段

Data 为 null。

### 11.3 测试场景总览

| 编号 | 场景 | 测试类型 | 简要说明 |
|------|------|---------|---------|
| E-6-001 | 删除 Entity | 正常参数 | 删除成功，再次查询返回 404 |
| E-6-002 | 删除存在子节点的 Entity | 业务规则 | 验证 ErrNum=409 |
| E-6-003 | 删除被 API-Key 挂载的 Entity | 业务规则 | 验证 ErrNum=409 |
| E-6-004 | 删除最大编号 Entity 后新建不复用 ID | 业务规则 | 删除后重建的 ID 序号大于被删 ID |
| E-6-005 | 子节点/挂载存在性计数条件归因与拒绝后零变更 | 引用完整性回归 | 仅有他人子节点不阻挡本 Entity 删除（Count 条件不漏）；有子/有挂载分别 409 且回读零变更（CountEntityList 内部改） |

### 11.4 测试场景详细设计

#### 11.4.1 E-6-001：删除 Entity（正常参数）

##### 设计思路

验证删除无子节点、未被挂载的 Entity 成功。

##### 前提数据准备

已创建无子节点、未被挂载的 Entity。

##### 执行步骤

1. 发送 DELETE 请求到 `/open-api/v1/entities/{id}`。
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

#### 11.4.2 E-6-002：删除存在子节点的 Entity（业务规则）

##### 设计思路

验证存在子 Entity 的节点不可删除。

##### 前提数据准备

已创建父 Entity 及子 Entity。

##### 执行步骤

1. 发送 DELETE 请求到父 Entity id。
2. 验证返回错误码。

##### 请求参数

URI：父 Entity id

##### 预期返回结果

**ErrNum**：409  
**ErrMsg**：存在子节点无法删除的错误信息  
**Data**：null

---

#### 11.4.3 E-6-003：删除被 API-Key 挂载的 Entity（业务规则）

##### 设计思路

验证被 API-Key 挂载的 Entity 不可删除。

##### 前提数据准备

已创建 Entity 并被 API-Key 挂载。

##### 执行步骤

1. 发送 DELETE 请求到该 Entity id。
2. 验证返回错误码。

##### 请求参数

URI：Entity id

##### 预期返回结果

**ErrNum**：409  
**ErrMsg**：Entity 被挂载无法删除的错误信息  
**Data**：null

#### 11.4.4 E-6-004：删除最大编号 Entity 后新建不复用 ID（业务规则）

##### 设计思路

验证 Entity ID 序号分配单调不回退：删除当前最大编号的 Entity 后，新建 Entity 的 ID 序号必须大于被删 ID，不会复用（issue #132 的 ABA 场景）。

##### 前提数据准备

已创建 Entity-Type `department`；创建一个 Entity 并记录其自动分配的 `id`。

##### 执行步骤

1. 发送 DELETE 请求删除该 Entity，验证删除成功。
2. 再次创建 Entity（仅传 `name`、`type`），记录新 `id`。
3. 断言新 ID 不等于被删 ID，且其序号大于被删 ID 序号。

##### 请求参数

第一步 URI：被删 Entity id  
第三步 Body：

```json
{
    "name": "ent_recreated",
    "type": "department"
}
```

##### 预期返回结果

第一步：**ErrNum**：200，Data 为 null。  
第三步：**ErrNum**：200，返回 `id` 满足 `seq(new_id) > seq(deleted_id)` 且 `new_id != deleted_id`。

---

#### 11.4.5 E-6-005：子节点/挂载存在性计数条件归因与拒绝后零变更（CountEntityList 内部改）

##### 设计思路

`entity/delete.go` 子节点检查由 `FetchEntityList({ParentID})` 改为 `CountEntityList({ParentID})`。最大的潜在缺陷是过滤条件转换漏字段（把「本 Entity 有无子节点」查成全库有子节点）或外部错误语义改变。本用例构造「**别的**父节点下有子节点、而目标节点 P2 无子节点」的场景，证明 `ParentID` count 条件精确归因；同时覆盖有子节点 409、有挂载 API-Key 409 两种拒绝路径，并对每次拒绝做回读零变更断言（skill 家族 3/5）。外部行为与既有 `E-6-001`~`003` 对称兼容（skill 家族 2/9 相邻接口回归）。

##### 前提数据准备

1. 独立类型 `tL1`（level=1）与子类型 `tL2`（level=2）（沿用 `TestEntity_Delete` 组内已建的两个类型，在 `TestEntity_Delete` 内 `E-6-004` 之后顺序追加，避免影响既有 001~003 基线；或单独写测试函数自建类型——实施推荐追加在 `TestEntity_Delete` 尾部子用例，使用独立新建的 Entity 不影响全局）。
2. 创建父 `P0`（`tL1`）及其下 1 个子节点 `C0`（`tL2`，挂在 `P0` 下）——用于验证「库中存在别人的子节点」。
3. 创建父 `P1`（`tL1`）及其下 3 个子节点 `C11, C12, C13`（`tL2`）——有子节点删除应 409。
4. 创建 `E2`（`tL1` 平级节点，无子节点）并创建 1 个挂载到 `E2` 的 API-Key（`testutil.CreateAPIKey(desc, E2)`）——有挂载无子节点应 409。
5. 创建 `P2`（`tL1`，无子节点、无挂载 API-Key）——自身无子节点（尽管库中有 `P0` 和 `P1` 的子节点）应正常删除 200。

##### 执行步骤

1. 记录基线：`GET /entities?type=<tL1>`（或 `parent_id` 查询）确认各 Entity 存在；尝试删除 `P1`（有 3 个子节点）。
2. `P1` 返回 409 后：回读 `GET /entities/{P1}` 详情，并用 `?parent_id=<P1>&page_size=20`（显式分页）查询子列表。
3. 尝试删除 `E2`（有挂载 API-Key，无子节点）；409 后回读 `E2` 详情并确认挂载 API-Key 详情仍可查到且 `entity_id` 不变。
4. 尝试删除 `P2`（自身无子节点但库中其他父有子节点）；验证 200 成功且详情回读 404。

##### 请求参数

DELETE `/open-api/v1/entities/{id}`（URI `id` 分别为 `P1`、`E2`、`P2`）；回读用 `GET /entities/{id}` 与 `GET /entities`（`parent_id`/`type` 过滤）。

##### 预期返回结果

- 步骤 1、2（`P1` 有子节点）：
  - DELETE 返回 **ErrNum=409**，`ErrMsg` 含 `entity has children`；
  - 拒绝后回读：`GET /entities/{P1}` 200 且 `name` 未变；`GET /entities?type=<tL2>&parent_id=<P1>` 显式分页 `total=3` 且 3 个子 ID `ElementsMatch` 等于 `{C11,C12,C13}`（回读零变更）。
- 步骤 3（`E2` 有挂载 API-Key）：
  - DELETE 返回 **ErrNum=409**（子节点 count 为 0 放行进入挂载 Key count 检查，命中挂载检查拒绝；`ErrMsg` 含 `associated api-keys`）；
  - 拒绝后回读：`E2` 详情 200 且字段不变，挂载 API-Key 详情 200 且 `entity_id` 仍为 `E2`。
- 步骤 4（`P2` 自身无子节点）：
  - DELETE 返回 **ErrNum=200**（证明 `ParentID` count 条件没有把 `P0`/`P1` 的子节点错误统计到 `P2` 头上）；
  - 随后 `GET /entities/{P2}` 返回 **404**。
- 清理顺序（`t.Cleanup`）：删 API-Key → 删 `C0`/`C11`/`C12`/`C13` 子节点 → 删 `P0`/`P1`/`E2` 父节点与实体（`tL2` 引用清空后再删类型）→ 删 `tL2`、`tL1` 类型。集合断言用 `ElementsMatch`，不用 `Contains` 代表全集。

---

## 12. 查询配额计划

### 12.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | Entity |
| 接口名称 | 查询配额计划 |
| 方法 | GET |
| 路径 | `/open-api/v1/entities/{id}/quota-plan` |
| 说明 | 查询 Entity 的配额计划，含实时余额 |

### 12.2 接口参数说明

#### 12.2.1 请求参数

##### URI 参数

| 参数名 | 类型 | 必填 | 说明 |
|--------|------|------|------|
| id | string | Y | Entity 标识 |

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
| E-7-001 | 查询 Entity 配额计划 | 正常参数 | 返回完整 quota_plan 含 balance |
| E-7-002 | 查询 RMB 配额余额精度 | 正常参数 | balance 从 Redis 实时读取，精度 1e-8 |

### 12.4 测试场景详细设计

#### 12.4.1 E-7-001：查询 Entity 配额计划（正常参数）

##### 设计思路

验证独立 quota-plan 接口返回完整配额计划与余额，余额从 Redis 实时读取。

##### 前提数据准备

已创建非无限配额 Entity。

##### 执行步骤

1. 发送 GET 请求到 `/open-api/v1/entities/{id}/quota-plan`。
2. 验证返回包含 `balance`。

> 注：当前集成测试使用内存 Mock Redis，测试进程无法直接写入 Redis 构造非零 used。非零 used 场景由 `model/quota`、`model/entity` 单元测试覆盖。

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
| balance.used | 0 | Equals |
| balance.remaining | 与 quota 一致 | Equals |

---

#### 12.4.2 E-7-002：查询 RMB 配额余额精度（正常参数）

##### 设计思路

验证 Entity 的 `unit=RMB` 配额余额支持 8 位小数精度，且余额从 Redis 实时读取。

##### 前提数据准备

已创建 `unit=RMB`、`quota=2000.12345678` 的 Entity。

##### 执行步骤

1. 创建 Entity 并 PATCH 为 `unit=RMB`、`quota=2000.12345678`。
2. 发送 GET 请求到 `/open-api/v1/entities/{id}/quota-plan`。
3. 验证返回 `unit=RMB`、`quota=2000.12345678`、`balance.used=0`、`balance.remaining=2000.12345678`。

> 注：当前集成测试使用内存 Mock Redis，测试进程无法直接写入 Redis 构造非零 used。RMB 精度场景由 `model/quota`、`model/entity` 单元测试覆盖。

##### 请求参数

URI：`id`

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| unit | "RMB" | Equals |
| quota | 2000.12345678 | Equals |
| balance.used | 0 | Equals |
| balance.remaining | 2000.12345678 | Equals |

---

## 13. 重置配额余额

### 13.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | Entity |
| 接口名称 | 重置配额余额 |
| 方法 | POST |
| 路径 | `/open-api/v1/entities/{id}/quota-plan/reset` |
| 说明 | 重置 Entity 的配额余额 |

### 13.2 接口参数说明

#### 13.2.1 请求参数

##### URI 参数

| 参数名 | 类型 | 必填 | 说明 |
|--------|------|------|------|
| id | string | Y | Entity 标识 |

##### Body 参数

| 参数名 | 类型 | 必填 | 说明 |
|--------|------|------|------|
| quota | int64 | N | 重置后的配额总量 |
| reason | string | N | 重置原因 |

#### 13.2.2 返回数据字段

| 参数名 | 类型 | 说明 |
|--------|------|------|
| id | string | Entity 标识 |
| previous_quota | int64 | 重置前配额 |
| new_quota | int64 | 重置后配额 |
| balance | object | 余额变更详情 |
| balance.previous_remaining | int64 | 重置前剩余量 |
| balance.new_remaining | int64 | 重置后剩余量 |
| balance.used | int64 | 当前已用量 |

### 13.3 测试场景总览

| 编号 | 场景 | 测试类型 | 简要说明 |
|------|------|---------|---------|
| E-8-001 | 重置配额余额 | 正常参数 | used=0，new_remaining=previous_quota |
| E-8-002 | 重置并修改 quota | 正常参数 | new_quota 和 new_remaining 同步更新 |
| E-8-003 | 重置 RMB 配额余额 | 正常参数 | 8 位小数精度保持 |
| E-8-004 | 重置 RMB 配额超过 9000 万元上限 | 合法性条件 | 验证 ErrNum=422 |
| E-8-005 | 重置 RMB 配额八位小数 | 边界值 | 前置 `0.28`、重置 `1000.12345678`，回读误差 ≤ 1e-8（issue #293） |
| E-8-006 | 重置 RMB 配额九位小数 | 合法性条件 | 验证 ErrNum=422，文案指向小数位（issue #293） |

### 13.4 测试场景详细设计

#### 13.4.1 E-8-001：重置配额余额（正常参数）

##### 设计思路

验证不传 quota 时按当前 quota 重置余额。

##### 前提数据准备

已创建非无限配额 Entity。

##### 执行步骤

1. 发送 POST 请求到 `/open-api/v1/entities/{id}/quota-plan/reset`。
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

#### 13.4.2 E-8-002：重置并修改 quota（正常参数）

##### 设计思路

验证传入 quota 时同步更新 quota 并重置余额。

##### 前提数据准备

已创建非无限配额 Entity。

##### 执行步骤

1. 发送 POST 请求，传入新的 `quota`。
2. 验证返回的 `new_quota` 和 `new_remaining` 均为新值，`used=0`。

##### 请求参数

```json
{
    "quota": 200000,
    "reason": "reset"
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| new_quota | 200000 | Equals |
| balance.new_remaining | 200000 | Equals |
| balance.used | 0 | Equals |

---

#### 13.4.3 E-8-003：重置 RMB 配额余额（正常参数）

##### 设计思路

验证 Entity 的 `unit=RMB` 配额重置可指定小数新配额，余额精度保持 8 位小数。

##### 前提数据准备

已创建 `unit=RMB`、`quota=50.5` 的 Entity，并产生一定用量。

##### 执行步骤

1. 发送 POST 请求到 `/open-api/v1/entities/{id}/quota-plan/reset`，`quota=300.1234`。
2. 验证返回 `previous_quota=50.5`、`new_quota=300.1234`。
3. 验证 `balance.used=0`、`balance.new_remaining=300.1234`。

##### 请求参数

```json
{
    "quota": 300.1234,
    "reason": "adjust entity rmb quota"
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| previous_quota | 50.5 | Equals |
| new_quota | 300.1234 | Equals |
| balance.used | 0 | Equals |
| balance.new_remaining | 300.1234 | Equals |

---

#### 13.4.4 E-8-004 ~ E-8-006：Entity RMB 重置配额的边界条件（issue #293）

##### 设计思路

重置接口（`POST /open-api/v1/entities/{id}/quota-plan/reset`）与创建/更新共享同一套小数位判据。
本组钉死上限与小数位两条边界；前置配额写入统一经 `testutil.MustPatch` 断言业务成功。

##### 执行步骤与预期

| TC | 前置 `quota` | 请求 `quota` | 预期 |
|----|--------------|--------------|------|
| E-8-004 | `50.5` | `90000000.01` | 422（上限） |
| E-8-005 | `0.28` | `1000.12345678` | 200；`previous_quota=0.28`、`new_quota=1000.12345678`、`balance.used=0`、`balance.new_remaining=1000.12345678`（误差 ≤ 1e-8） |
| E-8-006 | `200.8888` | `100.123456789` | 422（小数位） |

---

## 14. 更新配额计划时的余额调整

### 14.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | Entity |
| 接口名称 | 更新配额计划（余额差异化调整） |
| 方法 | `PUT` / `PATCH` |
| 路径 | `/open-api/v1/entities/{id}` |
| 说明 | 当请求体中包含 `quota_plan` 且 `quota`/`unit`/`unlimited` 任一发生变化时，调整 Redis 余额：`quota` 变化且单位不变时保留 used，`unit` 变化或 `unlimited` 切换时重置；普通属性修改不触发余额变更。 |

### 14.2 测试场景总览

| 编号 | 场景 | 测试类型 | 简要说明 |
|------|------|---------|---------|
| E-9-001 | 仅修改 quota（total_token）保留 used | 正常参数 | 无使用量时 `remaining=新 quota`；非零 used 由单元测试覆盖 |
| E-9-002 | RMB 配额仅修改 quota 保留 used | 正常参数 | 无使用量时精度保持 8 位；非零 used 由单元测试覆盖 |
| E-9-003 | 修改 unit 重置 used 与 remaining | 正常参数 | `used=0`，`remaining=新 quota` |
| E-9-004 | unlimited false -> true 重置为 sentinel | 正常参数 | `used=0`，`remaining=100000000` |
| E-9-005 | unlimited true -> false 按新 quota 初始化 | 正常参数 | `used=0`，`remaining=新 quota` |
| E-9-006 | 普通属性修改不影响配额余额 | 正常参数 | 修改 `allow_models` 等，余额不变 |
| E-9-007 | 仅修改 quota（单位不变）时保留非零 used | 正常参数 | 预置 Redis 剩余 400（used=600），修改 quota 为 800 后 `used=600`、`remaining=200` |
| E-9-008 | RMB 配额仅修改 quota 时保留非零 used | 正常参数 | 预置 Redis 剩余 400.0000（used=600.1234），修改 quota 为 800 后 `used=600.1234`、`remaining=199.8766` |
| E-9-009 | 配额总量修改为 0 后剩余额度展示清零、欠费保留在 Redis（回归 issue #136 / #1476） | 正常参数 | 预置 Redis 剩余 400（used=600），修改 quota 为 0 后 `remaining=0`（展示钳零）、`used=600`，Redis 余额为 **-600**（issue #1476：不再钳零，欠费保留） |
| E-9-010 | RMB 配额总量修改为 0 后剩余额度展示清零、欠费保留在 Redis | 正常参数 | 预置 Redis 剩余 400.0000（used=600.1234），修改 quota 为 0 后 `remaining=0`、`used=600.1234`，Redis 余额为 **-600.1234** |
| E-9-011 | 欠费余额（Redis 为负）下 used 超 quota、remaining 展示 0 | 正常参数 | 预置 Redis 余额 -100（used=1100 > quota=1000）后查询，`used=1100`、`remaining=0`（issue #1476） |
| E-9-012 | 欠费状态下调大配额仍不足时 remaining 保持为负 | 正常参数 | 预置余额 -100（used=1100），quota 调到 1050 后 Redis 为 **-50**、`used=1100`、`remaining=0`（欠费不被凭空抹掉） |
| E-9-013 | 欠费状态下调大配额覆盖欠费后 remaining 转正 | 正常参数 | 预置余额 -100（used=1100），quota 调到 2000 后 Redis 为 **900**、`used=1100`、`remaining=900` |

### 14.3 测试场景详细设计

> 说明：本组集成测试使用嵌入式 Redis（miniredis），测试进程可通过 `ServerManager.SetQuotaRemaining` / `GetQuotaRemaining` 直接读写 Redis，因此非零 used 路径（AK-9-007/008）与 quota 清零路径（AK-9-009/010）均在集成测试中覆盖。

#### 14.3.1 E-9-001：仅修改 quota（total_token）保留 used

##### 设计思路

验证单位不变、仅调额时，历史已用量 `used` 被保留，`remaining = 新 quota - used`（issue #1476 起不再钳零，可为负，见 14.3.12）。

##### 前提数据准备

已创建 `unit=total_token`、`quota=1000` 的 Entity。

##### 执行步骤

1. 发送 PATCH 请求，仅修改 `quota_plan.quota=500`（同单位）。
2. 通过 GET `/entities/{id}/quota-plan` 查询余额。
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

#### 14.3.2 E-9-002：RMB 配额仅修改 quota 保留 used

##### 设计思路

验证 `unit=RMB` 时，仅调额同样保留 `used`，小数计算精度保持 8 位。

##### 前提数据准备

已创建 `unit=RMB`、`quota=1000.1234` 的 Entity。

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

#### 14.3.3 E-9-003：修改 unit 重置 used 与 remaining

##### 设计思路

验证 `unit` 变化时，由于新旧单位无法直接换算，`used` 清零并按新 quota 重置。

##### 前提数据准备

已创建 `unit=total_token`、`quota=1000` 的 Entity。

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

#### 14.3.4 E-9-004：unlimited 由 false 改为 true 重置为 sentinel

##### 设计思路

验证切换为无限配额时，`used` 清零，`remaining` 置为 sentinel 值 `100000000`。

##### 前提数据准备

已创建有限配额 Entity。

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

#### 14.3.5 E-9-005：unlimited 由 true 改为 false 按新 quota 初始化

##### 设计思路

验证从无限配额切回有限配额时，按新 `quota` 初始化余额。

##### 前提数据准备

已创建 `unlimited=true` 的 Entity。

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

#### 14.3.6 E-9-006：普通属性修改不影响配额余额

##### 设计思路

验证仅修改 Entity 普通属性（如 `allow_models`）时，不触发 `ApplyQuotaPlanChange`，余额保持不变。

##### 前提数据准备

已创建有限配额 Entity。

##### 执行步骤

1. 发送 PATCH 请求，修改 `allow_models=["gpt-4"]`。
2. 查询 quota-plan 接口。
3. 验证 `balance.used=0`、`balance.remaining=1000`（未变更）。

##### 请求参数

```json
{
    "allow_models": ["gpt-4"]
}
```

##### 预期返回结果

**ErrNum**：200  
**ErrMsg**：success

**Data 字段校验**：

| 字段 | 预期值 | 校验方式 |
|------|--------|---------|
| allow_models | ["gpt-4"] | Equals |
| balance.used | 0 | Equals |
| balance.remaining | 1000 | Equals |

---


#### 14.3.7 E-9-007：仅修改 quota（total_token）保留非零 used

##### 设计思路

验证“仅修改 quota、单位不变”时保留已使用量：预置 Redis 剩余 400（即 used=600），将 quota 从 1000 修改为 800 后，`used` 保持 600，`remaining` 调整为 200。

##### 前提数据准备

已创建有限配额 Entity（total_token / RMB），并通过 `ServerManager.SetQuotaRemaining` 预置 Redis 余额。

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

#### 14.3.8 E-9-008：RMB 配额仅修改 quota 保留非零 used

##### 设计思路

验证 RMB 配额“仅修改 quota、单位不变”时保留已使用量（精度 1e-8 元）：预置 Redis 剩余 400.0000（used=600.1234），将 quota 从 1000.1234 修改为 800.0000 后，`used` 保持 600.1234，`remaining` 调整为 199.8766。

##### 前提数据准备

已创建有限配额 Entity（total_token / RMB），并通过 `ServerManager.SetQuotaRemaining` 预置 Redis 余额。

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

#### 14.3.9 E-9-009：配额总量修改为 0 后剩余额度展示清零、欠费保留在 Redis（回归 issue #136 / #1476）

##### 设计思路

回归 [ai-gateway-api#136](https://github.com/rainway-ai-gateway/ai-gateway-api/issues/136)：预置 Redis 剩余 400（used=600），将 total_token 配额总量修改为 0 后，`remaining` 展示清零（对外钳 0）、`used` 如实为 600。issue #1476 起调额不再对 `targetRemaining = 新quota - used` 钳零：Redis 余额为 **-600**，欠费保留在余额中（负值表示新配额仍不足以覆盖已用量，BFE 鉴权继续以 QuotaExhausted 拒绝）。

##### 前提数据准备

已创建有限配额 Entity（total_token / RMB），并通过 `ServerManager.SetQuotaRemaining` 预置 Redis 余额。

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

#### 14.3.10 E-9-010：RMB 配额总量修改为 0 后剩余额度展示清零、欠费保留在 Redis

##### 设计思路

RMB 配额的 quota 清零场景：预置 Redis 剩余 400.0000（used=600.1234），将 quota 从 1000.1234 修改为 0 后，`remaining` 展示清零、`used` 如实为 600.1234；issue #1476 起 Redis 余额保留为 **-600.1234**（1e-8 定点口径），不再钳零。

##### 前提数据准备

已创建有限配额 Entity（total_token / RMB），并通过 `ServerManager.SetQuotaRemaining` 预置 Redis 余额。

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

#### 14.3.11 E-9-011：欠费余额（Redis 为负）下 used 超 quota、remaining 展示 0

##### 设计思路

issue #1476：BFE 扣减改为全额执行后余额可为负（越过配额边界的用量不再被丢弃）。预置 Redis 余额 -100，`used = quota - remaining = 1000 - (-100) = 1100`，允许大于 quota；对外展示的 `remaining` 钳 0。修复前该场景 remaining 被钳 0，used 恒等于 quota=1000，超额 100 不可见。

##### 前提数据准备

已创建有限配额 Entity（quota=1000，total_token），并通过 `ServerManager.SetQuotaRemaining(entityID, -100, "total_token")` 模拟欠费。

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

#### 14.3.12 E-9-012：欠费状态下调大配额仍不足时 remaining 保持为负

##### 设计思路

issue #1476：`adjustQuota` 的 `targetRemaining = 新quota - used` 不再钳零。欠费状态（余额 -100，used=1100）下将 quota 调到 1050：`targetRemaining = 1050 - 1100 = -50` 写入 Redis，欠费不被调额凭空抹掉；`used` 保持 1100、展示 `remaining` 为 0，BFE 鉴权继续拒绝。修复前 -50 被钳为 0，欠费 50 被凭空清除。

##### 前提数据准备

已创建有限配额 Entity（quota=1000，total_token），预置 Redis 余额 -100。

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

#### 14.3.13 E-9-013：欠费状态下调大配额覆盖欠费后 remaining 转正

##### 设计思路

issue #1476：欠费状态（余额 -100，used=1100）下将 quota 调到 2000，`targetRemaining = 2000 - 1100 = 900`，鉴权恢复放行；`used` 保持 1100、`remaining` 展示 900。

##### 前提数据准备

已创建有限配额 Entity（quota=1000，total_token），预置 Redis 余额 -100。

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

1. 必须预先创建至少两种不同 `level` 的 Entity-Type 以验证层级约束。
2. 配额/余额用例依赖 Redis Mock。
3. 删除约束用例需要预先准备子 Entity 或挂载的 API-Key。

## 16. 注意事项

1. Entity 详情、创建、更新返回的 `quota_plan` 不含 `balance`，需通过独立 quota-plan 接口验证余额。
2. `name` 全局唯一，测试用例间注意清理。
3. 层级修改必须保证父节点 Entity-Type 的 `level` 小于当前节点。
4. 测试环境 `SkipTokenValidate=true`，无需认证头。
5. 自动生成的 Entity ID 为 `entity-{seq}`，序号来自 `entity_id_seq` 序列表且永不复用；用例间不能假设 ID 从 1 开始或连续，断言时应以相对大小（递增）而非绝对值为准。
6. 集成测试启动的是项目根目录预编译的 `ai-gateway-api.exe`，修改被测代码后必须先重新编译（`go build -o ai-gateway-api.exe .`），否则测试运行的是旧二进制。
7. 不要在集成测试中做多并发写请求：SQLite 文件库在多连接并发写下会触发 busy 等待直至请求超时（旧实现同样存在该限制），并发正确性由 DAO 层单元测试覆盖。
