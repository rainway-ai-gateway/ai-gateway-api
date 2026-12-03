# 变更摘要：路由多 Target 会话亲和全局配置（`/route-target-affinity`）

> **日期**: 2026-12-01 ｜ **状态**: 代码 ✅（控制面已实现，v0.3.0-dev）· 数据面 ✅（bfe v1.11.0-dev，已推送）｜ **接口**: 新增全局单例端点 `GET/PUT /route-target-affinity`
>
> 配套文档：接口定义明细见 [api-changes.md](./api-changes.md)；存储/导出/版本机制设计见 [design-changes.md](./design-changes.md)。

## 1. 背景

AI 路由规则支持多 `targets` 各配 `weight`，数据面默认**逐请求加权随机**选 target。同一多轮对话的连续请求被概率性打散到不同 `(cluster, model)`，推理实例侧的 prefix cache（KV cache）无法复用：每轮重新 prefill 全部历史 token，长会话 TTFT 线性恶化。

数据面已在 BFE v1.11.0-dev 实现 target 亲和（`ai_route.data` 顶层 `TargetAffinity`，Redis 绑定制：读绑定 → 未命中加权随机 + SetNX 首写者胜出 → 失败分档惩罚解绑 → Redis 故障 fail-open；详见 bfe 仓库 `docs/zh_cn/modifications/2026-12-01-ai-route-target-affinity/`）。本变更为**控制面配套**：为 `TargetAffinity` 提供统一管理入口（OpenAPI），并随 `ai_route.data` 导出供 BFE 消费。

语义要点（本变更只承载配置与导出，调度语义全部由 BFE 实现）：

| 决策点 | 约定 |
|--------|------|
| 配置位置 | 全局单例（`ai_route.data` 顶层 `TargetAffinity`），非 per-rule |
| 生效范围 | `Enabled=true` 对所有路由规则生效，但仅作用于命中规则 target 数 ≥2 的请求；单 target 规则零开销 |
| 会话标识 | 可配来源 `header`（推荐，对话级粒度）/ `api_key` / `ip`，可配回退；缺失回退加权随机（不报错） |
| 绑定 | Redis `bfe:ai:target_affinity` 命名空间（与 Key 亲和 `bfe:ai:key_affinity` 隔离），TTL 滑动续期，sha256(rule, owner_identity, session) 防租户串绑 |
| 故障语义 | Redis 故障/未配置整体 fail-open 为加权随机（与 SC10 Key 亲和一致） |

## 2. 变更

| 文件 | 变更 |
| - | - |
| `endpoints/openapi_v1/target_affinity/`（新增） | `GET` / `PUT /route-target-affinity` 处理器（PUT 为 upsert 全量替换语义，返回生效值） |
| `endpoints/openapi_v1/endpoints.go` | 注册路由 |
| `model/target_affinity/`（新增） | manager：字段级校验、默认值补齐、单例 upsert；回调式 mock 单测（≥70% 覆盖门槛） |
| `storage/rdb/target_affinity/`（新增） | DAO：单例表读写，`itxn.TxnStorager` 事务 |
| `db_ddl.sql` / `db_ddl_sqlite.sql` | 新增 `target_affinity_config` 表（单例行，`config` JSON 列） |
| `model/imods/ai_route_exporter.go` | `AiRouteDataExport` 新增 `TargetAffinity` 字段（InnerAPI→BFE 大写例外命名）；`AIRouteGenerator` 读单例存储并入导出（**恒导出**：空表由默认值对象承载，与 `ai_cache_semantic_settings` 同模式） |
| `test/integration/tests/schema/innerapi/schema.go` | AiRouteData schema 新增 `TargetAffinity` 属性（**不进 Required 列表**） |
| `test/integration/tests/route_target_affinity/`（新增） | OpenAPI 集成用例：PUT 全字段/部分省略回落默认/422 矩阵（12 子用例，含错误归因）+零变更/边界正值/非法 JSON；GET 空表默认值对象/写入回读；审计（成功 diff_keys 精确匹配、失败 #155 before 快照纪律）（design.md + RTA-1-001~005、RTA-2-001~002、RTA-3-001~002） |
| `test/integration/tests/innerapi/ai_route/` | InnerAPI 导出集成用例（IN-9-003~006）：空表恒导出默认值对象；PUT 配置 → 导出含字段且 Version 变化；重复 PUT 相同内容 → Version 不变（幂等）；被拒绝配置不泄漏进导出（版本与块均不变） |
| `design-docs/api-define/OpenAPI接口定义/route-target-affinity.md`（新增） | 接口定义文档（内容同 api-changes.md） |
| `design-docs/api-define/InnerAPI接口定义/ai-route.md` | 导出结构新增 `TargetAffinity` 顶层块说明（3.2 节：字段、默认值、恒导出与版本行为） |
| `model/ioperlog` | `resource_type` 新增 `target_affinity` 枚举 |

不变：RouteRule 及 `/global-route-rules` 等既有路由端点的请求/响应结构、`ai_route.data` 的 `route_rules` 部分。

## 3. 兼容性

- **版本机制免费获得**：导出为拉模式，版本 = 导出内容 md5；`TargetAffinity` 并入导出结构后，任何配置变更在下一次 InnerAPI 导出时自然产生新版本并被 conf-agent 拉取，**PUT 接口无需主动推送/失效逻辑**；重复提交相同内容 → 导出内容不变 → 版本不变（幂等）。
- **BFE 侧滚动升级无顺序要求**：旧版 BFE 的 `json.Unmarshal` 忽略未知顶层字段；先升控制面（导出多字段、旧 BFE 忽略）或先升 BFE（字段缺省 = 关闭）均可。
- **回滚**：`Enabled=false` 热加载即恢复加权随机；BFE 降级自动忽略字段；控制面回滚后导出不再含该字段（md5 变化产生新版本，BFE 按缺省关闭）。
- 存储：新表不影响任何既有表；旧版本控制面代码忽略该表。

## 4. 验证

- model 单测：`model/target_affinity` 8 用例（空表默认值/存值往返/坏行报错/upsert 补默认与审计/失败审计/RecordSetFailure 零写入），覆盖率 89.3%（门槛 70%）；
- `lib/validate`：9 子用例校验矩阵（枚举/条件必填/头名格式/TTL 边界）；
- endpoints：`endpoints/openapi_v1/target_affinity` 7 用例（GET 默认值/存值，PUT 全量/空体补默认/三类 422 零写入）；
- 导出器：`model/imods` 新增 TargetAffinity 恒导出（空表默认值）与存值透传用例；`endpoints/innerapi_v1/ai_route` 导出测试适配新签名；
- 全量：`go vet ./...` 干净；`go test ./model/... ./lib/... ./storage/... ./stateful/...` 全绿；`go test ./endpoints/...` 49 包全绿；
- 集成测试（本地 SQLite 离线环境，全部通过）：`tests/route_target_affinity` 9 用例（PUT 5 + GET 2 + 审计 2，含 422 矩阵 12 子用例错误归因与零变更断言、失败审计 #155 before 快照纪律）；`tests/innerapi/ai_route` IN-9-003~006（空表恒导出默认值、PUT→Version 变化、重复 PUT 幂等、拒绝防泄漏）；
- 待补：`make test-model-cover-gate` 需有 make 的环境执行。

## 5. 后续

- `ai-gateway-web` 全局设置页可视化（二期可选）；
- 惩罚 TTL 配置化字段（`penalty_ttl_429/5xx/auth`，二期按需）；
- RouteRule 级 opt-out 字段（若出现按规则关闭诉求）；
- 分布偏差告警与热点 Key 会话打散（二期）。
