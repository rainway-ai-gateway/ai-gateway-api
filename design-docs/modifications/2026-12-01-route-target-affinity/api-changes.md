# 接口变更说明：路由多 Target 会话亲和全局配置（`/route-target-affinity`）

## 1. 结论

- **新增**全局单例端点：`GET /route-target-affinity`（查询）+ `PUT /route-target-affinity`（全量更新，upsert 语义）；
- 无既有端点变更：RouteRule 及 `/global-route-rules`、`/api-keys` 等路由规则端点的请求/响应结构完全不动；
- 字段 snake_case（OpenAPI 规范）；`ai_route.data` 导出为 InnerAPI→BFE 大写例外（同 `Version`/`RouteRules`/`ClusterName` 先例）。

## 2. 数据模型

```json
{
  "enabled": false,
  "session_key": {
    "type": "api_key",
    "header_name": "",
    "fallback": "none"
  },
  "binding_ttl_seconds": 600,
  "failover_reselect": true
}
```

| 字段 | 类型 | 必填 | 默认值 | 说明 | 合法性条件 |
|------|------|------|--------|------|------------|
| `enabled` | bool | N | `false` | 启用多 target 亲和；缺省/false = 现状加权随机 | - |
| `session_key` | object | N | `{"type":"api_key","header_name":"","fallback":"none"}` | 会话标识提取规则；整体缺省取默认值 | - |
| `session_key.type` | string | N | `"api_key"` | 标识来源 | 仅 `header` / `api_key` / `ip`；其他 422 |
| `session_key.header_name` | string | 条件必填 | `""` | 请求头名称；`type=header` 时必填 | `type=header` 时：非空且合法 HTTP 头名（`[A-Za-z0-9-]`，不以 `-` 开头/结尾）；`type≠header` 时可为空，非空仍须合法头名（格式非法 → 422），运行时忽略 |
| `session_key.fallback` | string | N | `"none"` | 取不到时的回退来源 | 仅 `api_key` / `ip` / `none`；其他 422 |
| `binding_ttl_seconds` | int | N | `600` | 会话绑定 TTL（秒），滑动续期 | [1, 86400]；越界/非整数 422 |
| `failover_reselect` | bool | N | `true` | 首选 target 被惩罚/摘除时是否删除绑定并重新选址 | - |

**默认值口径**：所有字段均有默认值，PUT 未传即补默认（对齐 `/global-route-rules` 的 `enabled` 默认值先例）；传了 `session_key` 对象但漏传内部字段时，内部字段各自补默认，不做 422。

## 3. PUT /route-target-affinity

| 项目 | 值 |
| - | - |
| 含义 | 全量更新 Target 亲和全局配置（单例资源，upsert） |
| 版本 | v1 |
| method | PUT |

**执行逻辑**：

1. 解析 Body；非合法 JSON 或字段类型错误 → 422；
2. 字段级校验（见数据模型），违反 → 422 `Param Illegal`，错误信息指明字段；
3. 未传字段补默认值；
4. 单例 upsert（固定主键行；已存在则整体替换 `config` 内容）；
5. 记录操作日志（`resource_type=target_affinity`，`resource_id=global`，快照为全字段 map）；
6. 返回生效后的完整配置（补默认值后的回读）。

**版本生效说明**：本接口不主动触发下发；配置经下一次 InnerAPI 导出的版本机制（md5）生效。

**典型错误**：`session_key.type="foo"` → 422；`type=header` 且 `header_name=""` → 422；`binding_ttl_seconds=0/90000/"abc"` → 422。**不适用**：404（upsert 语义）、555/556（单例无重复概念）。

**成功响应示例**：

```json
{
  "ErrNum": 200,
  "ErrMsg": "success",
  "Data": {
    "enabled": true,
    "session_key": {"type": "header", "header_name": "X-Session-Id", "fallback": "api_key"},
    "binding_ttl_seconds": 600,
    "failover_reselect": true
  }
}
```

## 4. GET /route-target-affinity

读取单例记录。**空表 = 默认值**：记录不存在时 manager 以默认值对象返回（`enabled=false`，其余字段取默认值）；默认值常量定义在 model 层，**不预置默认数据行**（对齐 `ai_cache_semantic_settings` / `ai_context_settings` 单例设置模式，见 [规则文件顶层全局块的合并导出模式](../../sys-design/details/规则文件顶层全局块的合并导出模式.md)）。GET 恒返回默认或已保存配置，不存在 "Data 为 null" 态（与 `/global-route-rules` 的"异常删除后为 null"口径**不同**，以本模式为准）。GET 不记操作日志。

## 5. 权限

与 `/global-route-rules` 同级（Token 鉴权，不额外加管理员限制）。

## 6. Review 已定决策

| # | 决策点 | 结论 |
|---|--------|------|
| 1 | 端点命名 | `/route-target-affinity`（明确归属路由域，避免与 Key 亲和混淆） |
| 2 | `session_key.type` 默认值 | `api_key`（零调用方改造即可用） |
| 3 | PUT 未传字段语义 | 补默认值（全量替换），非 422 |
| 4 | `type≠header` 时 `header_name` | 可为空；非空仍校验格式，运行时忽略 |
| 5 | 惩罚 TTL 是否一期可配 | 否（BFE 侧硬编码对齐 SC10 默认 429→60s/其他→300s），二期按需加字段 |
