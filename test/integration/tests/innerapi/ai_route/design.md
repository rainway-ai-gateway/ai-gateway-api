# InnerAPI `ai-route` 导出集成测试设计

> 所属模块：`innerapi`（接口编号 `IN-9`，路径 `GET /inner-api/v1/configs/ai-route`）。
> 上级汇总文档：`../design.md` §14（本文档给出 `ai_route/` 子目录的模块概述、参数表、场景总览与详细设计）。
> 本次新增来源：[issue #338](https://github.com/rainway-ai-gateway/ai-gateway-api/issues/338) 修复（`AIRouteGenerator` 用单次 `FetchAllRouteRules` 预加载 + `routeRulesByID` map 替换 Key/Entity 循环内 `FetchRouteRulesByID` N+1）。变更设计见 `design-docs/modifications/2026-12-28-issue-338-ai-route-export-n-plus-1/`。

## 1. 模块概述与测试边界

`/configs/ai-route` 导出与 BFE `mod_ai_route` 消费的 `ai_route.data` 同构的 JSON：

- `Version`：配置版本号（14 位时间串格式 `20060102150405`，同 Topic 严格单调递增）；
- `TargetAffinity`：路由多 target 会话亲和单例配置，恒导出，空表导出默认值对象；
- `RouteRules`：路由表 map，key 为 `apikey_<key>`、`entity_<name>`、`global_default`；
- `ApikeyRouteTableBindings`：API-Key 明文字符串到路由表查找顺序数组的映射，顺序为 `apikey` → 直接 Entity → 自底向上祖先 Entity → `global_default`。

本次代码修复是**纯读取层批量预加载**，OpenAPI/InnerAPI 字段、默认值、版本签名与绑定规则不变。集成测试重点验证真实进程 + 真实数据库（默认 MySQL，回退 SQLite）下批量 map 组装与单查时代码的合同一致性。

**测试边界（明确不做的事）**：

1. **不在集成测试中直接断言服务端事务内 SQL 条数**：被测服务以子进程运行，跨进程按单次 HTTP 请求精确归属 SQL 数依赖 MySQL general log / `performance_schema` 高级配置，跨 MySQL/SQLite 与 CI 环境脆弱；固定 6 条 SELECT / 零单查由模型层单测 `fetchedByID`、`fetchedAll` 计数断言锁定。
2. **不在本地回环集成环境写 RTT/耗时阈值断言**：本地进程间通信 RTT 接近 0，修复前后均远低于 1500 ms，延迟断言无法拦截 N+1 回归；跨机房 RTT 收益按 `design-changes.md` §9 在部署环境实测验收。
3. **不破坏共享环境去断言全局空 map**：现有 `IN-9-002` 因“需禁用全部路由表”在代码中 `t.Skip`；新用例对禁用/无效规则一律按**本用例自建对象的导出表与绑定是否缺席**做精确断言，不要求其他对象不存在。

## 2. 接口参数与响应字段（合同依据）

合同唯一依据：`design-docs/api-define/InnerAPI接口定义/ai-route.md`。断言只按合同写，禁止按实现现状固化缺陷。

| 项目 | 值 |
|------|-----|
| 端点 | `/inner-api/v1/configs/ai-route`（完整路径 `/inner-api/v1/configs/ai-route`） |
| Method | GET |
| 鉴权 | `FeatureRoute + ActionExport`（测试配置已支持 InnerAPI 调用，见 `../design.md` §4） |

### 2.1 请求 Query 参数

| 参数名 | 类型 | 必填 | 默认值/合法条件 | 行为约定 |
|--------|------|------|----------------|----------|
| `version` | string | N | 无强制格式/长度校验；空或未传按首次拉取处理 | 等于服务端当前最新导出版本时 `Data` 返回 `null`；未传、空串、ZeroVersion 或与当前版本不等的普通字符串返回当前全量 `Data` |

### 2.2 响应关键字段与命名形态

响应外层为 `{ErrNum, ErrMsg, Data}`（生产序列化结构 `lib/xreq/result.go:116-124` `Result` 只有这三个输出字段；`WorkMode` 已在 2026-07-27 OpenAPI 优化中全量移除，部分 InnerAPI 旧文档示例未同步，本次不改变接口信封，测试也不对 `WorkMode` 写断言）。`Data` 字段：

| 字段 | 类型 | 合同约束 |
|------|------|----------|
| `Version` | string | 非空版本号，同一 Topic 内容变更时严格递增 |
| `TargetAffinity` | object | **恒导出**，非 null；默认值为 `Enabled=false`、`SessionKeyType="api_key"`、`SessionKeyHeader=""`、`SessionKeyFallback="none"`、`BindingTTLSeconds=600`、`FailoverReselect=true` |
| `RouteRules` | object(map) | 仅含 `enabled=true` 的路由表；表字段 `type`（`apikey`/`entity`/`global`）、`owner`、`rules` |
| `ApikeyRouteTableBindings` | object(map) | 值为字符串数组；仅当至少绑定一张启用路由表时存在该 Key 项（无启用表时不生成绑定项） |

**OpenAPI 入参 vs InnerAPI 导出字段命名对照（极易写混，必须区分）**：

| 对象 | OpenAPI 请求体键（创建/PATCH `route_rules`） | InnerAPI `ai-route` 导出键（`RouteRuleExport`） |
|------|--------------------------------------------|--------------------------------------------------|
| 规则条件 | `cond` | `Cond` |
| 规则名称 / 目标数组 / 兜底数组 | `name` / `targets` / `fallbacks` | `name` / `targets` / `fallbacks`（小写） |
| 集群名 | `cluster_name` | `ClusterName` |
| 模型 | `model` | `Model` |
| 权重 | `weight` | `Weight` |

`shared.AiRouteRuleParam` 的自定义 `UnmarshalJSON` 虽兼容旧 `Cond`/`ClusterName` 写法，但新用例统一使用 OpenAPI 规范 snake_case 键，并对**所有 setup 的 OpenAPI 写请求调用 `testutil.AssertSuccess(t, resp)`**，杜绝 setup 静默失败。

## 3. 公共测试数据配方与清理约定

为避免各用例依赖执行顺序或共享状态（尤其 `TargetAffinity` 表与 Global 规则可能被其他测试修改），每个顶层测试函数自采基线、自建 run-scoped 唯一对象，不假设 Global 一定开启或关闭：

- 命名唯一化：Entity/EntityType/规则名前缀使用 `testutil.UniqueName("<case-prefix>")` 或 `testutil.UniqueEntityTypeName()` / `testutil.UniqueEntityName()`；`route_rules` 的 `cluster_name` 使用 `"cl" + testutil.RandomString(8)`（纯小写字母数字，满足 `validate.ClusterName` 字符集与首尾规则；`validate.RouteRules` 不强制集群已建表）。
- 父子 Entity：分别创建 level=1（父类型 `typeP`）和 level=2（子类型 `typeC`）的 Entity-Type（与 `tests/entity/delete/delete_test.go:40-47` 一致）。
- 导出读取辅助：在 `ai_route_test.go` 或同包新测试文件中新增解析结构（如 `aiRouteFullExport{Version string; TargetAffinity *exportTargetAffinityConf; RouteRules map[string]routeTableView; ApikeyRouteTableBindings map[string][]string}`）及 `exportAIRouteFull(t)`（请求不带 `version`、断言 `ErrNum=200` 且 `Data` 非 `null`）与 `exportAIRouteWithVersion(t, version string, withQuery bool)`。表结构解析 DTO 使用 InnerAPI 导出 tag：`type`、`owner`、`rules`（`name`、`Cond`、`targets` 下 `ClusterName`/`Model`/`Weight`）。
- 判断 Global 是否启用：以本次导出响应中 `RouteRules["global_default"]` 是否存在为准构造期望绑定尾缀（存在则尾缀为 `global_default`，同时断言该表 `type="global"`、`owner="global"`），避免强改共享 Global 配置。
- DB 辅助：直读写 `api_keys.route_rules_id` / `entities.route_rules_id` 时使用 `testutil.OpenDB(t, sm)`（按后端自动选择 MySQL/SQLite 驱动），SQL 用占位符参数；不得直接读 `sm.DBPath`。
- 清理顺序：`t.Cleanup` 按 **删除 API-Key → 删除子/父 Entity → 删除 Entity-Type** 顺序执行（`testutil.DeleteAPIKey`、`testutil.DeleteEntity`、`testutil.DeleteEntityType`）；对通过 SQL 改过 `route_rules_id` 的对象，先恢复原 `route_rules_id` 再走 OpenAPI 删除，确保级联删除真实规则行、无孤儿残留。

## 4. 测试场景总览与编号

编号沿用 `innerapi` 模块 `IN-9`（接口序号 9），全部在 `tests/innerapi/ai_route/` 包内实现。

| 编号 | 场景 | 类型 / 对应缺陷家族 | 状态 |
|------|------|--------------------|------|
| IN-9-001 | 导出 ai-route 基础字段 | 正常参数 | 已实现 |
| IN-9-002 | ai-route 未启用路由表不导出 | 业务规则（原设计要求全局空） | 已实现但当前 `t.Skip`；本方案用 IN-9-007/010/012 做非全局破坏性替代 |
| IN-9-003 | `TargetAffinity` 空表恒导出默认值 | 家族 8 | 已实现 |
| IN-9-004 | PUT 配置驱动导出版本变化且字段生效 | 家族 8 | 已实现 |
| IN-9-005 | 重复保存相同内容版本幂等 | 家族 8 | 已实现 |
| IN-9-006 | 被拒绝的配置不泄漏进导出（TargetAffinity PUT 422） | 家族 3/4 | 已实现 |
| **IN-9-007** | 多级 Entity 共享 + Key/Entity/Global 三级绑定顺序与字段映射精确断言 | 家族 8 / 反面模式 4、7 | 本次新增 |
| **IN-9-008** | `version` 查询参数矩阵与连续未变更轮询 `Data:null` 原文形态 | 家族 8/11/12 | 本次新增 |
| **IN-9-009** | 局部规则变更驱动版本严格递增、旧版本参数拉取与未改规则不受影响 | 家族 6/8（#142 单调） | 本次新增 |
| **IN-9-010** | 悬空 `route_rules_id`（Key 级与 Entity 级）静默跳过且不中断层级链，恢复后导出复原 | 家族 5/8/12 | 本次新增（核心回归） |
| **IN-9-011** | API-Key PATCH 省略 `route_rules` 保留原值、422 拒绝回读零变更与导出防泄漏 | 家族 1/3/4/8 | 本次新增 |
| **IN-9-012** | 逐 Key 删除至失去引用后 Entity 表收敛、级联行清理与版本幂等 | 家族 5/8 | 本次新增 |

## 5. 新增用例详细设计

以下 6 个用例均要求：HTTP 请求层 `err == nil`、业务层 `ErrNum == 200`（负向用例除外）。断言路由表 map 的条目存在与集合关系时，对**本用例自建对象对应的 key 集合**做精确匹配，不对全局 map 做与共享数据冲突的 Contains 反证。

### 5.1 IN-9-007：多级 Entity 共享与三级绑定顺序/字段精确映射

- **设计思路**：验证批量预加载 map 后，共享同一父/子 Entity 的多个 Key 正确引用同一份 Entity 规则正文而不串号，`RouteRules` 表 key 唯一、`type`/`owner`/`rules` 与合同一致，绑定顺序严格为 Key → 直接 Entity → 祖先 Entity → Global。
- **前置数据准备**：
  1. 创建 `typeP`(level=1)、`typeC`(level=2) 及父 Entity `P`（`pName`）、子 Entity `C`（`cName`，`parent_id=P`）。
  2. PATCH `P` 的 `route_rules`：`enabled=true`，规则 `name=pRuleName`、`cond="default_t()"`、`targets=[{"cluster_name": c1, "model": "modelp", "weight": 100}]`、`fallbacks=[]`（断言 200）。同理 PATCH `C` 使用 `cRuleName` / `modelc` / `c2`。
  3. `CreateAPIKeyWithKey` 创建 `K1`（挂在 `C` 下，`entity_id=C` 业务 ID），PATCH `K1` 设置启用 Key 级规则（`name=kRuleName`、`cond="default_t()"`、target `cluster_name=c3, model="modelk", weight=100`）。再创建 `K2` 挂在 `C` 下（不设置 Key 级规则）。
  4. 读取基线导出，确认 `global_default` 是否存在，记 `globalSuffix`。
- **执行步骤与请求参数**：`GET /inner-api/v1/configs/ai-route`（不带 `version`）。
- **预期结果**：
  - `ErrNum=200`、`Version` 非空、`TargetAffinity` 非 nil。
  - `RouteRules` 中本用例涉及的表集合**恰好**为以下 4 张（若 `globalSuffix` 非空则额外含 `global_default`）：
    - `apikey_<K1.key>`：解析后 `type == "apikey"`、`owner == K1.key`；`rules` 长度 1，`rules[0].name == kRuleName`、`rules[0].Cond == "default_t()"`、`targets[0].ClusterName == c3`、`Model == "modelk"`、`Weight == 100`。
    - `entity_<cName>`：`type == "entity"`、`owner == cName`，`rules[0].name == cRuleName`、`Model == "modelc"`、`ClusterName == c2`。
    - `entity_<pName>`：`type == "entity"`、`owner == pName`，`rules[0].name == pRuleName`、`Model == "modelp"`、`ClusterName == c1`（与 C 表内容不同，验证 map 未把同一指针内容写错）。
  - `ApikeyRouteTableBindings[K1.key]` 用 `assert.Equal` 精确等于 `["apikey_"+K1.key, "entity_"+cName, "entity_"+pName] + globalSuffix`。
  - `ApikeyRouteTableBindings[K2.key]` 精确等于 `["entity_"+cName, "entity_"+pName] + globalSuffix`（K2 无 Key 级表，从直接 Entity 开始绑定）。
- **清理**：按 §3 顺序删除 `K1`、`K2`、`C`、`P`、两个 Entity-Type（用 `t.Cleanup` 保证失败时也清理）。

### 5.2 IN-9-008：`version` 参数矩阵与连续未变更轮询幂等

- **设计思路**：依据 `ai-route.md` §2（`version` 无强制格式/长度校验）与 §5（未变化返回 `Data: null`），锁定增量轮询的响应顶层形状（object vs null）与幂等性。
- **前置数据准备**：创建 1 个带启用 `route_rules` 的 Key（保证本用例有非空 `RouteRules` 内容）；读取一次完整导出得到 `V1` 及 `RouteRules`、`ApikeyRouteTableBindings`、`TargetAffinity` 快照。
- **执行步骤与请求参数**（依次串行执行）：
  1. 不带 `version` 参数 GET。
  2. `version=`（空 query 值，使用 `Get(aiRouteExportPath+"?version=")`）GET。
  3. `version=00010101000000`（ZeroVersion）GET。
  4. `version=not-a-version`（任意非当前版本字符串，验证合同“无强制格式校验”）GET。
  5. `version=<V1>`（当前最新版本）GET。
  6. 连续第 2、3 次 `version=<V1>` GET。
- **预期结果**：
  - 步骤 1–4：`ErrNum=200`，`Data` 非 null 且非空对象，`Data.Version == V1`，且解析后的 `RouteRules`、`ApikeyRouteTableBindings`、`TargetAffinity` 与初始快照 `assert.Equal` 完全一致（重读幂等、不受预加载 map 顺序影响）。
  - 步骤 5–6：`ErrNum=200`，且 `strings.TrimSpace(string(resp.Data)) == "null"`（直接对原始 JSON 文本断言，而非仅反序列化为 nil 指针），连续 3 次一致（`Data` 为接口内 typed nil 指针，`json:"Data,omitempty"` 下仍序列化为 `null`）。
- **清理**：删除自建 Key。

### 5.3 IN-9-009：局部规则变更的版本单调与未改对象隔离

- **设计思路**：验证批量 map 替换后，单点配置变更仍能正确改变导出内容与签名、推动版本单调递增（含连续同秒变更 `+1s` 抬升），且不污染未修改的 Entity/其他 Key 路由表。
- **前置数据准备**：按 §3 建立父/子 Entity（均带启用 `route_rules`）及挂在子 Entity 下的 `K1`、`K2`（均带各自启用 Key 级规则）。记录基线导出 `B0`（含 `V0`）。
- **执行步骤与请求参数**：
  1. PATCH `/open-api/v1/api-keys/<K1.id>`，body 为完整新 `route_rules`（将目标 `model` 从原值改为 `"modelv2"`，`weight` 仍为 100，`name` 保持原规则名）。断言 OpenAPI 返回 200。
  2. `GET /inner-api/v1/configs/ai-route`（不带 `version`）得 `B1`。
  3. 带 query `version=<B0.Version>` GET 得 `B2`；带 `version=<B1.Version>` GET 得响应 `R3`。
  4. 紧接着第二次 PATCH `K1` 的 `route_rules`，把目标 `model` 改为 `"modelv3"`（断言 200），立即 GET 不带 `version` 得 `B4`。
- **预期结果**：
  - `B1.Version != B0.Version` 且 `B1.Version > B0.Version`（14 位定宽时间串字典序即时间序）；`B1.RouteRules["apikey_"+K1.key].Rules[0].Targets[0].Model == "modelv2"`。
  - 未改动对象内容不变：`B1.ApikeyRouteTableBindings[K1.key]` 顺序不变；`B1` 中 `K2` 的表及绑定、`entity_<cName>`、`entity_<pName>` 表内容、`TargetAffinity` 与 `B0` 深度相等。
  - 步骤 3：`B2.Version == B1.Version`，且 `B2` 包含 `modelv2` 新内容（旧版本参数拉取到最新全量）；`R3` 的 `Data` 原始文本为 `"null"`。
  - `B4.Version > B1.Version`（即使落在同一墙钟秒也严格递增），`Model == "modelv3"`，用 `version=<B1.Version>` 再 GET 返回非 null 全量且含 `"modelv3"`。
- **清理**：删除 `K1`、`K2`、`C`、`P`、Entity-Type。

### 5.4 IN-9-010：悬空 `route_rules_id` 静默跳过且不中断层级链（核心回归）

- **设计思路**：产品 OpenAPI 通过嵌套 `route_rules` 管理规则、无法从接口直接传入失效 `route_rules_id`；本用例用 `testutil.OpenDB` 在真实 DB 中构造外键悬空（模拟规则行被清理但引用残留），验证 map 未命中与旧 `FetchRouteRulesByID` 返回 `(nil, nil)` 的行为一致：静默跳过该级、不报错（非 500），且 Key 级 miss 不影响 Entity 链、Entity 级 miss 不影响向上祖先回溯。该场景必须跑真实服务进程 + 真实 SQL，fake 单测无法替代。
- **前置数据准备**：
  1. 建父子 Entity：`P`（父，带启用规则 `pRuleName`）、`E`（子，`parent_id=P`，带启用规则 `eRuleName`）。
  2. 建 `K_a`（挂 `E` 下，带启用 Key 规则）与 `K_b`（挂 `E` 下，带启用 Key 规则）。
  3. 读取基线导出 `B_before`，断言包含 `apikey_<K_a.key>`、`entity_<E.name>`、`entity_<P.name>`。记录 `K_a` 在 `api_keys` 的原 `route_rules_id`（`SELECT route_rules_id FROM api_keys WHERE id = ?`，参数为 `K_a` 业务 `id`）和 `E` 在 `entities` 的原 `route_rules_id`（`WHERE entity_id = ?`）。
  4. 计算保证不存在的规则 ID：`SELECT COALESCE(MAX(id), 0) + 1000000 FROM route_rules` 得 `missingID`。
  5. 先用 SQL 将 `K_a` 的 `route_rules_id` 改为 `missingID`（只制造 Key 级悬空）做一次子断言；再把 `E` 的 `route_rules_id` 也改为另一个不存在的 ID（`missingID + 1`，或将 `missingID+1` 直接用于 E）制造 Entity 级悬空。
- **执行步骤与请求参数**：
  - 步骤 A（仅 `K_a` 的 `route_rules_id` 悬空）：`GET /inner-api/v1/configs/ai-route`（不带 `version`）。
  - 步骤 B（`K_a` 与 `E` 的 `route_rules_id` 均悬空）：再次 GET 不带 `version`；随后恢复两者的原 `route_rules_id`（SQL `UPDATE ... SET route_rules_id = ?`），再 GET 一次。
- **预期结果**：
  - 步骤 A：`ErrNum == 200`（非 500/404），`RouteRules` 中**不存在** `apikey_<K_a.key>`（用 `_, ok := RouteRules[...]` 断言 false），而 `RouteRules` 仍包含 `entity_<E.name>`、`entity_<P.name>`；`ApikeyRouteTableBindings` 中 `K_a.key` 的绑定精确等于 `["entity_"+E.name, "entity_"+P.name] + globalSuffix`（跳过 Key 级但继续 Entity 链和 Global）。`K_b` 的表与绑定不受 `K_a` 影响。
  - 步骤 B：`ErrNum == 200`，`RouteRules` 中同时不含 `apikey_<K_a.key>` 和 `entity_<E.name>`，但仍含 `entity_<P.name>`；`K_a` 的绑定精确等于 `["entity_"+P.name] + globalSuffix`（Entity 级 map miss 后仍沿 `parent_id` 回溯到祖父 `P`）。
  - 恢复 `route_rules_id` 后：导出 `ErrNum=200`，`RouteRules` 与 `ApikeyRouteTableBindings` 与 `B_before` 深度相等（自悬空态恢复为原内容；版本号因 `config_versions` 以最新行签名比较且单调递增，**不要求等于旧版本号**，仅断言非空且 `Version` 有效）。
  - DB 只读回查：未恢复前的其他数据未被误改（`K_b` 的 `route_rules_id` 与基线一致）。
- **清理**：`t.Cleanup` 兜底先执行 `UPDATE` 恢复原 `route_rules_id`（忽略已恢复幂等），再按序删除 `K_a`、`K_b`、`E`、`P` 和 Entity-Type。

### 5.5 IN-9-011：PATCH 省略字段保留、4xx 回读零变更与导出防泄漏

- **设计思路**：覆盖集成测试方法论三个高频家族在路由规则上的组合回归（家族 1 省略字段、家族 3 4xx 后回读零变更、家族 4 拒绝配置防泄漏 + 家族 8 导出版本一致），并确保真实管理面写接口的校验/事务在批量预加载改造后未受影响。
- **前置数据准备**：创建带启用 `route_rules` 的 Key `K`（`route_rules` 含非默认 `name`/`cond`/`model`/`weight=100`/`enabled=true`），创建后先 GET `/open-api/v1/api-keys/<K.id>` 记录返回中的 `route_rules` 原始 JSON 片段 `origRuleJSON`；再 GET InnerAPI 导出记录 `before`（`Version` 与解析后的完整 `Data` 内容）。
- **执行步骤与请求参数**：
  1. **省略字段**：PATCH `/open-api/v1/api-keys/<K.id>`，body **只传** `{"description": testutil.UniqueName("desc-only")}`（不含 `route_rules`）。断言 OpenAPI `ErrNum=200`。
  2. 随后 GET `/open-api/v1/api-keys/<K.id>` 回读 `route_rules`，再 GET InnerAPI `/configs/ai-route`。
  3. **非法变更**：PATCH 同一 Key，body 携带 `route_rules.rules[0].targets[0].weight = 50`（其余字段同原规则，`cluster_name` 合法、规则名不变），整体 `route_rules` body 结构完整（`enabled=true`、含 `name`/`cond`/`targets`）。断言响应 `ErrNum == 422`。
  4. 步骤 3 后立即 GET `/open-api/v1/api-keys/<K.id>` 回读，并 GET InnerAPI `/configs/ai-route`。
- **预期结果**：
  - 步骤 1–2：GET 回读的 `route_rules` 与 `origRuleJSON` `require.JSONEq`（可用 `string` 原始 `json.RawMessage` 或反序列化 map 后比较）；InnerAPI 导出的 `Version` 与 `before.Version` 相等（说明内容 MD5 签名未变）、`RouteRules`/`ApikeyRouteTableBindings` 与 `before` 完全一致；`description` 回读为新值（证明 PATCH 本身生效，只是未动 `route_rules`）。
  - 步骤 3：`ErrNum == 422`（非 200/500），`ErrMsg` 包含 `"weight"`（对应 `validate.go:699` `total weight must be 100`，错误可归因）。
  - 步骤 4：GET Key 详情回读的 `route_rules` 与 `origRuleJSON` `JSONEq`（零变更回读）；InnerAPI 导出的 `Version` 仍等于 `before.Version`，且导出 `Data`（除 `Version` 外整个结构）与 `before` 逐字段一致——被拒绝的 `weight=50` 规则未泄漏进 `RouteRules`。
- **清理**：删除 Key `K`。

### 5.6 IN-9-012：逐 Key 删除至失去引用后收敛、级联清理与版本幂等

- **设计思路**：`AIRouteGenerator` 按存活 Key 回溯 Entity 链生成 `RouteRules` 表（既有组装算法，`路由规则管理.md` §7.3），Entity 表在失去最后一个 Key 引用时即从导出消失，而 Entity 自身的 `route_rules` 行仍留在库中直到删除 Entity。本用例用两个 Key 逐次删除区分这两种状态，既验证预加载 map 不残留已失效引用、级联删除只清理目标行，也验证导出内容未变时版本签名幂等（不误 bump 版本）。
- **前置数据准备**：创建带启用规则 `eRuleName` 的 Entity `E`（name `eName`）与挂在 `E` 下、各带启用规则的 `K1`、`K2`。读取基线导出 `B0`（含 `apikey_<K1.key>`、`apikey_<K2.key>` 与 `entity_<eName>`），并用 OpenDB 读出三者的原 `route_rules_id`。
- **执行步骤与请求参数**：
  1. `DELETE /open-api/v1/api-keys/<K1.id>`（断言 200），GET `/configs/ai-route` 得 `B1`；查 `route_rules` 中 K1、K2、E 三个规则 ID 各自的 `COUNT(*)`。
  2. `DELETE /open-api/v1/api-keys/<K2.id>`（断言 200），GET `/configs/ai-route` 得 `B2`；再次查三行 `COUNT(*)`。
  3. `DELETE /open-api/v1/entities/<E.id>`（断言 200），GET `/configs/ai-route` 得 `B3`；查 `E` 规则行 `COUNT(*)`。
- **预期结果**：
  - 步骤 1：`B1` 不含 `apikey_<K1.key>`、绑定 map 不含 `K1.key`；但**仍含** `apikey_<K2.key>` 和 `entity_<eName>`（K2 仍引用 E）。K1 规则行 `COUNT(*)=0`，K2 与 E 规则行各 `COUNT(*)=1`（精准级联，不误删邻居）。`B1.Version > B0.Version`。
  - 步骤 2：`B2` 不含 `apikey_<K2.key>`，也不再含 `entity_<eName>`（E 已无存活 Key 引用），绑定 map 不含 `K2.key`；K2 规则行 `COUNT(*)=0`，E 规则行仍 `COUNT(*)=1`（Entity 未删）。`B2.Version > B1.Version`。
  - 步骤 3：E 规则行 `COUNT(*)=0`（Entity 删除级联清理生效）；`B3` 不含上述任何 Key/Entity 表，`RouteRules` 和 `ApikeyRouteTableBindings` 与 `B2` 深度相等，且 **`B3.Version == B2.Version`**（E 表在步骤 2 已从导出移除，步骤 3 不再改变导出内容，MD5 签名一致复用最新版本号，与 `UpsertConfigLastExportedVersion` 语义一致）。
- **清理**：`t.Cleanup` 幂等调用 `DeleteAPIKey`/`DeleteEntity`/`DeleteEntityType` 清理可能未删成功的资源。

## 6. `ai-gateway-api-integration-test-design` 12 项检查清单核对

| # | 检查项 | 本次适用性与落点 |
|---|--------|------------------|
| 1 | PATCH/PUT 省略字段保留原值 | **已覆盖**：IN-9-011 步骤 1 只传 `description`，断言 OpenAPI `route_rules` 回读与导出内容/版本均不变。 |
| 2 | PUT/PATCH 对称性 | **本次 N/A**：修复未改任何 PUT/PATCH 校验逻辑；IN-9-011 只针对 Key PATCH 省略语义回归，不新增无关校验矩阵。 |
| 3 | 4xx 拒绝路径回读零变更 | **已覆盖**：IN-9-011 步骤 3–4 在 422 后同时做 OpenAPI 回读和 InnerAPI 导出零变更断言。 |
| 4 | 非法值矩阵 + 错误归因 + 防泄漏 | **已覆盖核心路径**：IN-9-011 用 `weight=50`（总和 ≠100）验证 422、`ErrMsg` 含 `weight`、InnerAPI 导出零泄漏；其余 `route_rules` 入参校验矩阵属 OpenAPI 域（已在 `api_key` 套件覆盖），不在导出域重复。 |
| 5 | 跨对象引用存在性与悬空引用 | **已覆盖**：IN-9-010 专门构造 Key/Entity 到不存在 `route_rules.id` 的悬空引用，验证不报错、不误删其他引用、恢复后收敛；正常创建/删除引用收敛见 IN-9-012。 |
| 6 | 更新副作用与状态连续性 | **已覆盖相关面**：IN-9-009 修改 K1 规则不影响共享 Entity 表、K2 规则表及 `TargetAffinity`；配额/限流计数不属本模块导出职责。 |
| 7 | 审计/操作日志断言 | **本次 N/A**：仅改 InnerAPI 只读导出读取方式，未改审计记录逻辑；写接口审计由 `operation_log` 套件覆盖。 |
| 8 | InnerAPI 导出字段存在性、版本单调、原文形态 | **已覆盖**：IN-9-007 精确断言 `type`/`owner`/`Cond`/`ClusterName`/`Model` 与绑定顺序（非宽松 Contains）；IN-9-008 对 `Data:null` 做 `resp.Data` 原文文本断言；IN-9-009 断言连续变更版本严格递增。 |
| 9 | 数值精度/科学计数法 | **本次 N/A**：导出字段仅有 `Weight`/`BindingTTLSeconds` 等整数与字符串/布尔，无高精度小数或定点金额。 |
| 10 | MySQL 并发（`//go:build mysql`） | **本次 N/A（不加形式主义用例）**：本次修复为单事务只读查询批量化，不涉及并发写/ID 分配/行锁抢占；同 Topic 并发导出 `config_versions` 唯一键冲突已由 #318 专项机制覆盖。 |
| 11 | 查询参数矩阵与顶层形状 | **已覆盖**：IN-9-008 覆盖 `version` 省略、空串、ZeroVersion、任意非当前版本字符串、当前版本（多次），并区分顶层 `Data` object 与 JSON `null` 两种形状。 |
| 12 | 合同一致性核对 | **已执行**：所有断言以 `ai-route.md` 为准；同时修正了 `../design.md` §14 文档滞后（漏列 `TargetAffinity` 返回字段和 003–006 场景、统计表算术偏差），不改动接口合同本身。 |

**资源命名与运行隔离**：Entity/Entity-Type/规则/Key description 均带 `testutil.Unique*` 随机后缀；集成测试默认独立建库（MySQL `ai_gateway_it_*`），包内顶层测试串行执行；禁止并行修改共享 Global 或 `TargetAffinity` 单例而不恢复。
