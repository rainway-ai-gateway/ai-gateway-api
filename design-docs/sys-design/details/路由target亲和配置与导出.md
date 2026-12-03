# 路由 Target 亲和配置与导出

> 沉淀来源：`2026-12-01-route-target-affinity`。BFE 数据面实现见 bfe 仓库 `docs/zh_cn/modifications/2026-12-01-ai-route-target-affinity/`（v1.11.0-dev）。本文描述控制面侧：配置入口、存储、与 `ai_route.data` 导出的合并方式。

## 1. 背景与定位

AI 路由规则多 `targets` 默认逐请求加权随机，同一会话（多轮对话）的请求被打散到不同 `(cluster, model)`，上游 prefix cache（KV cache）无法复用。数据面解法为 **target 会话亲和**：Redis 绑定（`rule × session → (cluster, model)`，TTL 滑动续期、失败分档惩罚、fail-open），配置载体为 `ai_route.data` 顶层的全局 `TargetAffinity` 块。

控制面按[规则文件顶层全局块的合并导出模式](./规则文件顶层全局块的合并导出模式.md)承载：单例设置表 + 生成器合并导出。

## 2. 存储

- 表：`target_affinity_config`（单例，单行覆盖式全量读写；结构见[数据库设计文档](../数据库设计文档.md) §4.7）；
- **空表 = 默认值，不预置默认行**：默认值常量定义在 model 层（`enabled=false`、`session_key.type=api_key`、`binding_ttl_seconds=600`、`failover_reselect=true`），注释标注与 BFE `setDefaults` 的两侧同步义务；Get 空表返 `(nil, nil)` 由 manager 转默认值对象；
- OpenAPI：`GET` / `PUT /route-target-affinity`（PUT 为 upsert 全量替换语义，返回补默认值后的生效值；定义见 `api-define/OpenAPI接口定义/route-target-affinity.md`）；
- 操作日志：`resource_type=target_affinity`，`resource_id=global`（单例固定，对齐 ai_cache settings 先例）。

## 3. 导出合并

- `AiRouteDataExport`（`model/imods/ai_route_exporter.go`）新增 `TargetAffinity *TargetAffinityExport`（json `TargetAffinity`，InnerAPI→BFE 大写例外命名，同 `Version`/`RouteRules` 先例）；未配置时由默认值对象承载（非 nil），即**恒导出**——生成器无分支，设置与规则生命周期解耦；
- 字段：`Enabled` / `SessionKeyType` / `SessionKeyHeader` / `SessionKeyFallback` / `BindingTTLSeconds` / `FailoverReselect`（BFE DTO 中 `FailoverReselect` 为 `*bool`，区分缺省默认 true 与显式 false，两侧语义一致）；
- 集成 schema：`test/integration/tests/schema/innerapi/schema.go` 的 AiRouteData 新增 `TargetAffinity` 属性（object，**不进 Required 列表**）；
- 升级一次性版本跳变：存量部署首次导出即含新顶层键 → md5 变化 → 产生一个新版本被 conf-agent 拉取；旧版 BFE `json.Unmarshal` 忽略未知字段（已有该行为），滚动升级无顺序要求。

## 4. 版本机制

沿用 `iversion_control` 标准流程，无框架改动：全局块进入导出内容 → MD5 签名 → 设置变更驱动版本流；重复 PUT 相同内容 → 签名不变 → 版本不变（幂等）；亲和配置与路由规则变更在同一次导出中原子生效。

## 5. 与既有模式的对照

| 维度 | ai-cache `Semantic` | ai-context `Defaults` | 本特性 `TargetAffinity` |
|------|--------------------|-----------------------|------------------------|
| 设置表 | `ai_cache_semantic_settings` | `ai_context_settings` | `target_affinity_config` |
| 导出载体 | `ai_cache.data` | `context_rule.data` | `ai_route.data` |
| 导出顶层键 | `Semantic` | `Defaults` | `TargetAffinity` |
| OpenAPI | `/ai-cache-semantic-settings` | `/ai-context-settings` | `/route-target-affinity` |
| 空表语义 | 默认值（model 层常量） | 默认值（model 层常量） | 默认值（model 层常量） |

差异点：本特性的导出消费方是 `mod_ai_route` 的**既有路由数据文件**（非独立规则文件模块），生成器为 `AIRouteGenerator`（`ConfigTopicProductAIRoute = "ai_route"`），与 `route_rules` 共用同一版本流——这带来"升级一次性版本跳变"（§3），为三个实例中独有。

## 6. 边界

- 连接类配置（Redis 地址）不进导出：复用 BFE `bfe.conf [AIKeyAffinity]` 段，经 conf-agent 下发，与规则生命周期无关；
- 调度语义（绑定/惩罚/TTL 执行/fail-open）全部由 BFE 实现，控制面仅承载配置与导出；
- 二期可选：惩罚 TTL 配置化、RouteRule 级 opt-out、分布偏差告警。
