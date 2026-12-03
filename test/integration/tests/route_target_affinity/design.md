# Route Target Affinity 测试用例设计文档

## 1. 模块概述

Route Target Affinity（路由多 target 会话亲和全局配置）是配合 BFE `mod_ai_route` 多 target 会话亲和（Redis 绑定制，提升跨集群 KV cache 命中率）的单例调优资源：**单行覆盖式全量读写**，不提供 `/{id}`、无 PATCH、无历史版本。四个业务字段均可省略走文档默认值（`enabled=false` / `session_key={type:api_key,header_name:"",fallback:none}` / `binding_ttl_seconds=600` / `failover_reselect=true`）；空设置表时 GET 返回**默认值对象（HTTP 200 非 404）**。配置独立于路由规则集合维护，但共享同一条 `ai_route.data` Inner 导出版本流（导出顶层 `TargetAffinity` 块恒导出，见 `innerapi/ai_route` 模块 IN-9-003~005）。

## 2. 接口列表

| 编号 | 接口名称 | 方法 | 路径 | 说明 |
|------|----------|------|------|------|
| RTA-1 | 全量更新亲和全局配置 | PUT | `/open-api/v1/route-target-affinity` | upsert（不存在插入、存在整行覆盖）；校验失败 422 且设置不变 |
| RTA-2 | 查询亲和全局配置 | GET | `/open-api/v1/route-target-affinity` | 空表返默认值对象；写入后回读全量 |

## 3. 测试用例统计

| 接口 | 测试用例数 |
|------|-----------|
| 全量更新亲和全局配置（PUT） | 5 |
| 查询亲和全局配置（GET） | 2 |
| 审计/操作日志 | 2 |
| **合计** | **9** |

## 4. 认证方式

测试环境配置 `SkipTokenValidate=true`，所有请求无需携带认证头。OpenAPI 权限 `FeatureRoute + ActionUpdate/ActionRead`，测试环境均跳过。

## 5. 目录结构

```
route_target_affinity/
├── design.md
├── update/
│   └── update_test.go            # RTA-1-001 ~ RTA-1-005（PUT）
├── get/
│   └── get_test.go               # RTA-2-001 ~ RTA-2-002（GET）
└── audit/
    └── audit_test.go             # RTA-3-001 ~ RTA-3-002（操作日志）
```

## 6. 全量更新亲和全局配置（PUT）

### 6.1 接口信息

| 项目 | 值 |
|------|-----|
| 模块 | Route Target Affinity |
| 接口名称 | 全量更新亲和全局配置 |
| 方法 | PUT |
| 路径 | `/open-api/v1/route-target-affinity` |
| 说明 | 单事务 upsert 单行表；四个字段均可省略走默认；校验失败整体 422、设置不变、记录失败审计 |

### 6.2 接口参数说明

#### 6.2.1 请求参数（Body）

| 参数名 | 类型 | 必填 | 说明 | 合法性条件 |
|--------|------|------|------|------------|
| enabled | bool | N | 是否启用多 target 亲和 | 默认 `false` |
| session_key | object | N | 会话标识提取规则 | 整体缺省取默认；内部字段各自补默认 |
| session_key.type | string | N | 会话标识来源 | `header`/`api_key`/`ip`，默认 `api_key`，大小写敏感 |
| session_key.header_name | string | 条件必填 | 请求头名称 | `type=header` 时必填；任意 type 下非空即须为合法 HTTP 头名（`[A-Za-z0-9-]`，≤64 字符，不以 `-` 开头/结尾） |
| session_key.fallback | string | N | 首选来源取不到时的回退来源 | `api_key`/`ip`/`none`，默认 `none`，大小写敏感 |
| binding_ttl_seconds | int | N | 会话绑定 TTL（秒） | [1, 86400]，默认 600；显式 `0` 属越界 |
| failover_reselect | bool | N | target 失效时是否删绑定重新选址 | 默认 `true` |

#### 6.2.2 返回数据字段

| 参数名 | 类型 | 说明 |
|--------|------|------|
| enabled | bool | 生效值（补默认后） |
| session_key | object | 生效值，恰含 `type`/`header_name`/`fallback` 3 子键 |
| binding_ttl_seconds | int | 生效值 |
| failover_reselect | bool | 生效值 |

> 响应**不含时间戳字段**（单例全量覆盖资源，与 `ai_cache_semantic_settings` 的存储后响应不同——本资源不暴露 created_at/updated_at），顶层键集合恒为 4。

### 6.3 测试场景总览

| 编号 | 场景 | 测试类型 | 缺陷家族 | 简要说明 |
|------|------|---------|---------|---------|
| RTA-1-001 | 全字段自定义 | 正常参数 | - | PUT 全字段自定义 → 200 回显；GET 回读逐字段一致；键集合精确 |
| RTA-1-002 | 部分字段省略回落默认 | 正常参数 | 家族1 | 仅 enabled / 仅 session_key.type / 空对象 → 省略字段回落默认；整行覆盖（上次自定义值不保留） |
| RTA-1-003 | 422 边界矩阵 | 异常参数 | 家族3/4/7 | 表驱动 12 子用例：type/fallback 枚举、header 条件必填、头名格式、TTL 越界/类型错、enabled 类型错 → 全 422 + 错误消息可归因到字段（家族4）+ GET 零变更 |
| RTA-1-004 | 边界正值 | 边界值 | 家族4 | ttl∈{1,86400}、type∈{ip,header}、非 header 类型空头名/合法非空头名 → 200 且回读一致 |
| RTA-1-005 | 非法 JSON | 异常参数 | 家族3 | 非 JSON 请求体 → 422 + GET 零变更 |

### 6.4 测试场景详细设计

#### 6.4.1 RTA-1-001：全字段自定义

PUT `{"enabled":true,"session_key":{"type":"header","header_name":"X-Session-Id","fallback":"api_key"},"binding_ttl_seconds":300,"failover_reselect":false}` → 200；响应四字段精确回显；顶层键集合恰 4 键、`session_key` 恰 3 子键；GET 回读与 PUT 响应 DeepEquals。

#### 6.4.2 RTA-1-002：部分字段省略回落默认（家族1）

- 仅 `enabled=true` → `session_key` 全默认、`ttl=600`、`failover_reselect=true`；
- 仅 `session_key.type=ip`（上次写入 enabled=true）→ `enabled` 回落 false（整行覆盖语义，非字段合并）、`header_name=""`、`fallback=none`；
- 空对象 `{}` → 全默认值。

#### 6.4.3 RTA-1-003：422 边界矩阵（家族3/4/7）

先落合法基线（`enabled=true, type=header/X-Trace-Id/ip, ttl=120, failover=false`）并取快照；12 个负向子用例各自断言：`ErrNum=422`（且非 500，家族7）、错误消息可归因到具体字段（家族4，校验器产生的 10 例断言字段名子串；JSON 类型错 2 例由 BindJSON 兜底、消息不含字段名，跳过归因）、GET 快照与基线 DeepEquals（家族3 零变更）。锁定点：

- `type="foo"` / `fallback="xx"`：枚举非法；
- `type=header` 缺 `header_name`、或显式 `header_name=""`：条件必填缺失；
- `header_name` 含空格 / 以 `-` 开头结尾 / 65 字符：头名格式（**任意 type 下非空即校验**，含 `type=api_key` 携带场景）；
- `ttl=0`（显式 0 属越界，未传才补默认）/ `ttl=86401` / `ttl="abc"`；
- `enabled="yes"`、`session_key="header"`：JSON 类型错。

#### 6.4.4 RTA-1-004：边界正值（家族4 边界±1）

`ttl=1`、`ttl=86400`、`type=ip + fallback=ip`、`type=header + header_name="A1"`（最小合法头名）、`type=api_key + header_name=""`、`type=api_key + header_name="X-Session-Id"`（非 header 类型允许合法非空头名，运行时忽略）→ 200，PUT 响应与 GET 回读逐字段一致。

#### 6.4.5 RTA-1-005：非法 JSON

`RawBody("PUT", path, "not-json")` → 422 且 GET 零变更。

---

## 7. 查询亲和全局配置（GET）

### 7.1 测试场景总览

| 编号 | 场景 | 测试类型 | 缺陷家族 | 简要说明 |
|------|------|---------|---------|---------|
| RTA-2-001 | 空表默认值对象 | 边界值 | 家族11 | 空表 GET → 200（非 404）默认值；顶层恰 4 键、`session_key` 恰 3 子键，无任何时间戳 |
| RTA-2-002 | 写入后回读一致 | 正常参数 | 家族1 | PUT 自定义 → GET 回读一致；PUT 响应与 GET DeepEquals |

### 7.2 测试场景详细设计

#### 7.2.1 RTA-2-001：空表默认值对象（家族11）

单例空表**非 404**：GET 返回 200 默认值对象；顶层键集合 `ElementsMatch` 精确 `{enabled, session_key, binding_ttl_seconds, failover_reselect}`、`session_key` 精确 `{type, header_name, fallback}`；值锁定 `false / api_key / "" / none / 600 / true`。

> 本用例依赖包内源码顺序最先执行：Go 测试按源码顺序串行运行，本包内唯一写操作在 RTA-2-002。

#### 7.2.2 RTA-2-002：写入后回读一致（家族1）

PUT `{"enabled":true,"session_key":{"type":"header","header_name":"X-Trace-Id","fallback":"ip"},"binding_ttl_seconds":120,"failover_reselect":false}` → GET 回读逐字段一致；PUT 响应与 GET 响应 DeepEquals。

---

## 8. 审计/操作日志

### 8.1 测试场景总览

| 编号 | 场景 | 测试类型 | 缺陷家族 | 简要说明 |
|------|------|---------|---------|---------|
| RTA-3-001 | 成功更新产生审计 | 正常参数 | 家族7 | PUT → 审计 `target_affinity`/`global`/`update`/status=1；`diff_keys` ElementsMatch 精确 4 变更字段（#201 禁 Contains） |
| RTA-3-002 | 校验失败产生失败审计 | 异常参数 | 家族7/#155 | 422 拒绝 → status=2 + error_msg 可归因；`before` 快照取自库中存储而非请求体（#155 纪律） |

### 8.2 测试场景详细设计

#### 8.2.1 RTA-3-001：成功更新产生审计（家族7）

PUT 全字段自定义（相对空表默认值 4 字段全变更）→ `WaitForOperationLog(resource_type=target_affinity, action=update, status=1)`：`resource_id`/`resource_name` 恒为 `global`；`change_summary` 含 `before`/`after`/`diff_keys`，`diff_keys` 精确匹配 `{enabled, session_key, binding_ttl_seconds, failover_reselect}`。

#### 8.2.2 RTA-3-002：校验失败产生失败审计（家族7 + #155）

承接 RTA-3-001 写入的 `enabled=true`；PUT `{"enabled":false,"binding_ttl_seconds":0}` → 422 → `WaitForOperationLog(status=2)`：`error_msg` 含 `binding_ttl_seconds`（可归因）；`change_summary.before.enabled=true`——**before 取自库中快照而非被拒绝的请求体**（请求体为 false），锁定 issue #155 纪律。

> 本包用例依赖源码顺序串行执行（RTA-3-002 的 before 断言依赖 RTA-3-001 的写入）。

---

## 9. 依赖与数据准备

1. 本模块为全局单例，无跨资源引用；测试间状态按源码顺序传递（PUT 用例在前、GET 用例在后，各包独立服务器与数据库）。
2. Inner 导出侧（顶层 `TargetAffinity` 块恒导出、配置变更驱动版本流、重复保存幂等、**被拒绝的配置不泄漏进导出**）由 `tests/innerapi/ai_route` 模块 IN-9-003~006 覆盖。
3. 校验规则出处：`lib/validate.TargetAffinity`（type∈header/api_key/ip、fallback∈api_key/ip/none 大小写敏感、header_name 条件必填 + 格式、ttl∈[1,86400] 显式 0 越界）。

## 10. 注意事项

1. 每个负向用例（422）都必须带"GET 零变更"断言（家族3）。
2. 本资源响应**恒为 4 顶层键**（无时间戳形态差异）：与 `ai_cache_semantic_settings` 的"默认值对象/存储后对象"两种键形态不同，键集合断言统一锁定。
3. `header_name` 的格式校验对**任意 type** 生效（非空即校验），这是与"仅 header 类型校验"直觉相反的锁定点，RTA-1-003 中 `type=api_key + 非法头名` 子用例专门覆盖。
