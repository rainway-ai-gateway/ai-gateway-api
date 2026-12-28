# Issue #338 API 变更说明：无接口契约变更

## 1. 结论

本次为 `GET /inner-api/v1/configs/ai-route` 的**纯后端查询性能修复**（消除 `route_rules` N+1 单查），**OpenAPI 与 InnerAPI 均无字段、请求参数、响应结构、默认值或校验规则变更**。本文按 `ai-gateway-api-rd-workflow` Phase 1 要求记录核对结论；接口合同继续以 `design-docs/api-define/InnerAPI接口定义/ai-route.md` 为唯一依据，该文件无需修改。

## 2. OpenAPI 变更

无。`/api-keys`、`/entities`、`/route-tables`、`/global-route-rules`、`/route-target-affinity` 等 OpenAPI 的路径、方法、鉴权、请求体、响应体、状态码与校验规则全部不变。

## 3. InnerAPI 变更核对（`/configs/ai-route`）

| 项目 | 修复前（现行合同 `ai-route.md`） | 修复后 | 是否变化 |
|------|----------------------------------|--------|----------|
| 端点 / Method / 前缀 | `/inner-api/v1/configs/ai-route`，GET | 同左 | 无 |
| 鉴权 | `FeatureRoute + ActionExport`（`Authorization: Token ...`） | 同左 | 无 |
| Query 参数 `version` | `string`，非必填，无强制格式/长度校验；空或未传按首次拉取处理 | 同左 | 无 |
| 顶层响应包装 | 生产 `lib/xreq/result.go` `Result` 输出 `ErrNum`、`ErrMsg`、`Data`（`ai-route.md` 示例仍含历史遗留的 `WorkMode`，2026-07-27 已全量移除，本次不改动信封） | 同左 | 无 |
| `Data` 顶层字段 | `Version`（string）、`TargetAffinity`（object，恒导出）、`RouteRules`（object）、`ApikeyRouteTableBindings`（object） | 同左 | 无 |
| `TargetAffinity` 字段与默认值 | `Enabled=false`、`SessionKeyType="api_key"`、`SessionKeyHeader=""`、`SessionKeyFallback="none"`、`BindingTTLSeconds=600`、`FailoverReselect=true` | 同左 | 无 |
| `RouteRules` / 表结构 | key 为 `apikey_<key>`、`entity_<name>`、`global_default`；表字段 `type`、`owner`、`rules`（`name`/`Cond`/`targets`/`fallbacks`）；仅导出 `enabled=true` 的表 | 同左 | 无 |
| 绑定顺序 | `apikey` → 直接 Entity → 向上祖先 Entity → `global`（`global_default`） | 同左 | 无 |
| 配置未变化响应 | HTTP 200，`Data: null`，不新增 `config_versions` 记录 | 同左（且查询 SQL 固定为 6 条 SELECT） | 无（仅耗时下降） |
| 悬空 `route_rules_id` | 对应规则行不存在时跳过该级规则，不报错 | 同左（map miss 与 `FetchRouteRulesByID` 的 `(nil, nil)` 对齐） | 无 |
| 数据库读取失败 | 导出失败、事务回滚、不更新 `config_versions`，按既有错误处理返回失败响应 | 同左（批量查询失败同样中断导出并回滚） | 无 |

## 4. 请求与响应示例（保持现状）

请求示例（与 `ai-route.md` §2 一致）：

```shell
curl -X GET "http://api-server:port/inner-api/v1/configs/ai-route?version=00010101000000" \
  -H "Authorization:Token TOKEN_STRING"
```

首次/全量拉取响应形态（完整示例见 `ai-route.md` §4）：

```json
{
    "ErrNum": 200,
    "ErrMsg": "success",
    "Data": {
        "Version": "<配置版本号>",
        "TargetAffinity": {
            "Enabled": false,
            "SessionKeyType": "api_key",
            "SessionKeyHeader": "",
            "SessionKeyFallback": "none",
            "BindingTTLSeconds": 600,
            "FailoverReselect": true
        },
        "RouteRules": {},
        "ApikeyRouteTableBindings": {}
    }
}
```

配置未变化（`version` 等于当前最新版本）响应形态（与 `ai-route.md` §5 一致）：

```json
{
    "ErrNum": 200,
    "ErrMsg": "success",
    "Data": null
}
```
