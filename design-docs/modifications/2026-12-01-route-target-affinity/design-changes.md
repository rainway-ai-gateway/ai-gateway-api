# 设计变更说明：`TargetAffinity` 存储、导出与版本机制

## 1. 存储设计

**模式**：对齐 `model/ai_cache` 语义 settings 的单例存储先例——manager（`model/target_affinity/`）+ storager 接口 + `storage/rdb/` DAO，事务走 `itxn.TxnStorager`。

**DDL 草案**（MySQL `db_ddl.sql` + SQLite `db_ddl_sqlite.sql`，实施时对齐 ai_cache settings 表风格）：

```sql
CREATE TABLE target_affinity_config (
    id          BIGINT       PRIMARY KEY AUTO_INCREMENT,
    config      TEXT         NOT NULL,              -- 亲和配置 JSON 全量
    created_at  DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
);
-- 单例行，id 固定为 1；单例语义在 manager 层保证（upsert by 固定 id）
```

- `config` 列存完整 JSON（与路由规则表 JSON 存储惯例一致），字段级校验在 manager 层完成，数据库不做 CHECK；
- 快照（操作日志 before/after）为全字段 map，仿 ai_cache settings 的 `...ToMap` 做法。

## 2. InnerAPI 导出格式

`model/imods/ai_route_exporter.go`：

```go
type AiRouteDataExport struct {
    Version                  string                       `json:"Version"`
    TargetAffinity           *TargetAffinityExport        `json:"TargetAffinity"`   // 新增
    RouteRules               map[string]*RouteTableExport `json:"RouteRules"`
    ApikeyRouteTableBindings map[string][]string          `json:"ApikeyRouteTableBindings"`
}

// 字段命名遵循 InnerAPI→BFE 导出的大写例外（00-common.md 命名规范 §3，
// 同 Version/RouteRules/ClusterName 先例）
type TargetAffinityExport struct {
    Enabled            bool   `json:"Enabled"`
    SessionKeyType     string `json:"SessionKeyType"`
    SessionKeyHeader   string `json:"SessionKeyHeader"`
    SessionKeyFallback string `json:"SessionKeyFallback"`
    BindingTTLSeconds  int    `json:"BindingTTLSeconds"`
    FailoverReselect   bool   `json:"FailoverReselect"`
}
```

**生成逻辑**：`AIRouteGenerator` 新增一步——读亲和单例存储；空表由 manager 转**默认值对象**承载，即**恒导出**（生成器无分支，设置与规则生命周期解耦，与 `ai_cache_semantic_settings`/`ai_context_settings` 同模式，见 `sys-design/details/规则文件顶层全局块的合并导出模式.md`）。未配置时导出 `"TargetAffinity": {"Enabled": false, ...默认值}`，BFE 视为关闭；旧版 BFE `json.Unmarshal` 忽略未知顶层字段。

**配套**：`test/integration/tests/schema/innerapi/schema.go` 的 AiRouteData schema 新增 `TargetAffinity` 属性（object，**不加入 Required 列表**，保持旧数据兼容）。

## 3. 版本机制（关键事实）

配置导出为**拉模式**：conf-agent 轮询 InnerAPI 导出端点；导出版本 = 导出内容 JSON 的 md5（`model/iversion_control` 的 `Sign()` + `UpsertConfigLastExportedVersion()`）。

- `TargetAffinity` 并入 `AiRouteDataExport` 后，**任何亲和配置变更在下一次导出时自然产生新版本并被拉取，PUT 接口无需任何主动推送/失效逻辑**；
- **幂等免费**：重复 PUT 相同内容 → 导出内容不变 → md5 不变 → 版本不变，conf-agent 无感知；
- **升级一次性版本跳变**：`TargetAffinity` 恒导出（默认值对象承载），存量部署升级后**首次导出**即因新顶层键产生一个新版本被 conf-agent 拉取（旧 BFE 忽略未知字段，无行为影响）；此后空配置下导出版本稳定；
- 亲和配置变更与路由规则变更在同一次导出中原子生效（单文件单版本）。

## 4. 操作日志

| 项 | 值 |
|----|----|
| resource_type | 新增枚举 `target_affinity`（`model/ioperlog`） |
| resource_id / resource_name | 固定 `global`（单例无寻址字段，对齐 ai_cache settings 固定 resource id 先例） |
| action | `update`（PUT） |
| 快照 | before/after 均为默认值补齐后的全字段 map |
| GET | 不记操作日志（系统惯例） |

## 5. 测试要求

| 层 | 内容 |
|----|------|
| model 单测 | 校验矩阵（枚举非法/条件必填/越界/类型错）；默认值补齐（含 `session_key` 内部字段各自补默认）；upsert（首次创建/整体替换）；导出生成（空表→默认值对象、已配置→字段映射）；回调式 mock，≥70% 覆盖 |
| endpoints 测试 | GET/PUT 200；422 各分支；405（POST → Allow）；401 |
| InnerAPI 集成 | ① PUT 配置 → 导出含 `TargetAffinity`（默认值补齐后）且 `Version` 变化；② 重复 PUT 相同内容 → `Version` 不变；③ 空表 → 导出含默认值对象（`Enabled=false`）且旧导出数据（无该字段）schema 校验通过 |
| schema 集成 | `schema.go` 新增属性后，旧导出数据校验仍通过 |

## 6. 实施清单（建议顺序）

1. DDL（双份）+ storager/DAO + manager（校验/默认值/upsert）+ 单测；
2. OpenAPI 端点（handler + 路由注册）+ 操作日志 + endpoints 测试；
3. `api-define` 文档（新增 `route-target-affinity.md`）；
4. 导出合并（`AiRouteDataExport` + `AIRouteGenerator`）+ schema 声明 + InnerAPI 集成用例；
5. `make test-model-cover-gate` 全绿。
