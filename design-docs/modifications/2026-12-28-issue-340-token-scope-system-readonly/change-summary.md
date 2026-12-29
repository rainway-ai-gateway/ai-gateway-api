# Issue #340 变更摘要：创建 Token 支持 Scope `SystemReadonly`（系统管理只读）

> 对应上游 Issue：[rainway-ai-gateway/ai-gateway-api#340](https://github.com/rainway-ai-gateway/ai-gateway-api/issues/340)（创建 Token 选择 Scope「系统管理（只读）」报错：`Scope 必须是 [System Support] 中的一个`）
>
> 配套文档：[api-changes.md](./api-changes.md)、[design-changes.md](./design-changes.md)

## 1. 背景

### 1.1 问题现象

控制台「用户管理 → 创建 Token」选择「系统管理（只读）」（提交 `scope: "SystemReadonly"`）时，`POST /open-api/v1/auth/tokens` 返回参数非法错误：

```
参数非法，Scope必须是[System Support]中的一个
```

导致控制台无法创建只读系统管理 Token，该功能不可用。

### 1.2 根因核实结论（源码直读，与 issue 定位一致）

1. **结构体标签枚举漏了 `SystemReadonly`**：`endpoints/openapi_v1/auth/token_create.go:37` 中：
   ```go
   Scope *string `json:"scope" validate:"required,oneof=System Support"`
   ```
   go-playground/validator 的 `oneof` 按空格分隔候选值，仅放行 `System` 和 `Support`。全仓 grep 确认 `oneof=.*System` 只此一处，无其他同类漏标。
2. **结构体标签校验先于自定义 `Validate()`**：`newTokenCreateParam` 调用 `xreq.BindJSON`（`lib/xreq/param.go:114`），内部 `validateData`（`lib/xreq/validate.go:35`）先执行 `ValidateData`（go-playground/validator 标签校验），通过后才调用参数结构体的 `Validate()`。因此 `SystemReadonly` 在进入 `TokenCreateParam.Validate()` 前就被 `oneof` 拦截；validator 中文翻译把 `oneof` 参数直接拼成 `[System Support]`，即为用户看到的报错文案。
3. **业务校验与契约本身均允许 `SystemReadonly`**：
   - `lib/validate/validate.go:419` `Scope()` 明确允许 `System` / `SystemReadonly` / `Support` 三者，非法值返回 `"scope must be System, SystemReadonly or Support"`。
   - `model/iauth/authorization.go:32` 定义了 `ScopeSystemReadonly = "SystemReadonly"`。
   - 接口契约 `design-docs/api-define/OpenAPI接口定义/auth.md:352` 已写明枚举值为 `System`、`SystemReadonly`、`Support`。
   - 集成测试 Schema `test/integration/tests/schema/openapi/auth.go:44` 的 `TokenSchema` 枚举也为 `["System", "SystemReadonly", "Support"]`。
4. **既有测试未覆盖到标签校验层与 `SystemReadonly` 取值**：
   - 单元测试 `endpoints/openapi_v1/auth/validator_test.go` 的 `TestTokenCreateParamValidate` 直接调用 `tc.param.Validate()`，绕过了 `xreq.BindJSON` 中的 struct tag 校验，且合法用例只有 `System`（`SystemReadonly` 和 `Support` 均未覆盖）。
   - 集成测试 `test/integration/tests/auth/create_token/create_token_test.go` 覆盖了 `System`（AUTH-9-001）和 `Support`（AUTH-9-002），唯独缺 `SystemReadonly` 的创建用例，因此漏检。

### 1.3 契约依据

- `design-docs/api-define/OpenAPI接口定义/auth.md` §创建 Token（L352）：`scope` 必填，枚举值 `System`、`SystemReadonly`、`Support`。
- 本次属于实现向既有契约对齐的 bug 修复，**API 契约无变更**，`api-define/` 无需修改。

## 2. 修复方案

### 2.1 方案选型

| 方案 | 做法 | 评价 |
|------|------|------|
| **方案 A（推荐）** | `Scope` 标签改为 `validate:"required"`，去掉 `oneof`，枚举统一交给 `Validate()` → `validate.Scope()` | 单一事实来源，后续调整 Scope 枚举只需改 `validate.Scope()` 一处，避免 tag 与业务校验再次漂移；非法值报错文案清晰（列出全部 3 个合法值），且 `Validate()` 返回错误会被 `xerror.WrapParamError` 包装为 422 |
| 方案 B | 标签改为 `validate:"required,oneof=System SystemReadonly Support"` | 改动最小，但保留了两处枚举定义，仍有漂移风险；非法值仍报 validator 的 `[System SystemReadonly Support]` 拼接文案 |

推荐 **方案 A**：`Scope` 保留 `required` 标签做非空指针拦截（同时保证后续 `Validate()` 中 `*p.Scope` 解引用安全），取值枚举完全复用已有的 `validate.Scope()`。

### 2.2 具体改动

**改动 1：`endpoints/openapi_v1/auth/token_create.go`**

```go
type TokenCreateParam struct {
	Name  *string `json:"name" validate:"required,min=1"`
	Scope *string `json:"scope" validate:"required"`
}
```

`TokenCreateParam.Validate()`（`validate.TokenName(*p.Name)` + `validate.Scope(*p.Scope)`）及下游 `iauth` / DAO 逻辑均无需改动。

**改动 2：不改 OpenAPI 文档与集成测试 Schema**

`auth.md` 与 `test/integration/tests/schema/openapi/auth.go` 的枚举已经包含 `SystemReadonly`，核对一致即可，无代码/文档改动。

### 2.3 修复后行为

| 请求 `scope` | 修复前 | 修复后 |
|--------------|--------|--------|
| `System` | 200 | 200（不变） |
| `Support` | 200 | 200（不变） |
| `SystemReadonly` | 422 `Scope必须是[System Support]中的一个` | **200**，可正常创建只读系统管理 Token |
| 非法值（如 `Product`、`Other`） | 422（被 `oneof` 拦截） | 422（被 `validate.Scope()` 拦截，提示 `scope must be System, SystemReadonly or Support`） |
| 缺省 / `null` / 空字符串 `""` | 422（`required` / `oneof`） | 422（缺省/`null` 由 `required` 拦截；`""` 由 `validate.Scope()` 拦截） |

## 3. 测试计划

### 3.1 单元测试（`endpoints/openapi_v1/auth/validator_test.go`）

1. 扩展 `TestTokenCreateParamValidate` 表驱动用例（直接测 `Validate()`）：
   - 合法：`SystemReadonly`（新增）、`Support`（补充）、`System`（已有）→ 无错误。
   - 非法：`Other`（已有）、空字符串 `""`（补充）→ 报错。
2. **补充覆盖 struct tag + `Validate()` 完整链路的用例**（防止再次只测 `Validate()` 而漏掉 tag 拦截）：
   - 直接调用 `xreq.ValidateData(param, nil)` 验证标签校验结果，或构造 HTTP 请求调用 `newTokenCreateParam(req)`（内部走 `xreq.BindJSON`）：
     - `{"name":"token_ro","scope":"SystemReadonly"}` → 不报错；
     - `{"name":"token_1","scope":"System"}` / `"Support"` → 不报错；
     - `{"name":"token_1","scope":"Other"}`、`{"name":"token_1"}`（缺 scope）、`{"name":"token_1","scope":""}` → 报错。

### 3.2 集成测试（`test/integration/tests/auth/create_token/create_token_test.go`）

在 `TestAuth_CreateToken` 表驱动中追加（沿用既有编号序列，不新建目录）：

| 用例编号 | 请求体 | 期望 |
|--------------|--------|------|
| AUTH-9-009 创建 SystemReadonly Token 及只读权限验证 | `{"name": UniqueTokenName(), "scope": "SystemReadonly"}` | `ErrNum=200`；详情回读 `scope=SystemReadonly`；用新 Token（独立 client）读详情 200、DELETE 自身 402，且管理端回读原记录未被删除 |
| AUTH-9-010 非法/边界 scope 矩阵与拒绝后零变更 | scope 分别为 `""`、缺省、`null`、`"systemreadonly"` | 均 `ErrNum=422`，且管理端回读详情 `ErrNum != 200`（未落库） |

> 用例详细设计已按 Phase 6 先行登记在 `test/integration/tests/auth/design.md` §14（含模块概述、参数表、统计与场景总览同步更新）。`TokenSchema`（枚举已含 `SystemReadonly`）在 Phase 8 核对。

### 3.3 验收判据

- 控制台「创建 Token」选择「系统管理（只读）」提交成功，不再出现 `[System Support]` 报错。
- 使用该 Token 调用读类接口正常放行，调用写类接口被拒绝（符合 `auth.md` 对 `SystemReadonly` 的定义）。
- `go test ./endpoints/openapi_v1/auth/...` 及 auth 相关集成测试通过。

## 4. 兼容性与发布

| 项 | 结论 |
|----|------|
| 行为变化 | 仅放宽了对契约本就合法的 `SystemReadonly` 的误拦截；其余合法/非法输入的通过与否不变 |
| 错误文案变化 | 非法 `scope` 的错误信息由 validator 拼接的 `[System Support]` 变为 `scope must be System, SystemReadonly or Support`（更准确，ErrNum 仍为 422） |
| 数据迁移 / DDL | 无；`tokens` 表 `scope` 存储不受影响 |
| 导出 / 数据面 | 无改动 |
| 前端配合 | 无需前端改动，前端 `CreateToken.vue` 原本就提交 `SystemReadonly` |

## 5. 状态

- [x] 根因核实与修复方案设计（本文档 + `api-changes.md` + `design-changes.md`）
- [x] `api-define` 核对：`auth.md` §2.8 已含 `System`/`SystemReadonly`/`Support` 三值枚举，契约无需改动
- [x] `sys-design` 同步：`接口层设计文档.md` §4.2.1、`模型层设计文档.md` §4.2（`model/iauth`）权限模型、`details/认证授权机制.md` §6 中过时的「scope 仅 System/Support」描述已修正
- [x] 代码实现（`endpoints/openapi_v1/auth/token_create.go` 去掉 `Scope` 的 `oneof` 标签；`go test ./endpoints/openapi_v1/auth/... ./lib/validate/...` 通过）
- [x] 单元测试补充（`validator_test.go`：`TestTokenCreateParamValidate` 补 `SystemReadonly`/`Support`/空串用例；新增 `TestNewTokenCreateParamBindJSON` 覆盖 `BindJSON` 完整标签+业务校验链路；`go test ./model/... ./lib/... ./endpoints/...` 全量通过）
- [x] 集成测试补充（`create_token_test.go`：AUTH-9-009 / AUTH-9-010；已先更新 `auth/design.md` §14；重建 `ai-gateway-api.exe` 后 `./tests/auth/create_token/...`、`token_detail/...`、`token_list/...` 全部通过）
- [x] Schema 测试与回归验证（`./tests/schema/...` OpenAPI schema 全部通过；`./tests/auth/...` 16 个子包 `-p 1` 全过；`go test -count=1 ./model/...` 全过）
- [ ] 控制台手工验收「系统管理（只读）」Token 创建并关闭 issue #340（需人工/QA 环境执行）

## 6. 实施校准记录（skill 流程执行中确认的事实）

1. **`make` 不可用时的等价验证**：当前 Windows 环境无 `make` 命令，`test-model` 目标定义为 `go test -v ./model/...`，已用 `go test -count=1 ./model/...` 完成等价回归（全部通过）。
2. **测试客户端 Token 请求头格式**：`testutil.Client` 的 `Token` 字段在 `doRequest` 中被拼为 `Authorization: Bearer ...`，而服务端 Token 认证方案为 `Authorization: Token <token>`（`user_probe.go`）。AUTH-9-009 中通过独立 client 副本的 `Headers` 显式设置 `Authorization: Token ...` 解决，未改动公共测试工具（避免影响既有依赖 `Bearer` 行为的用例）。
3. **只读写拒绝错误码口径**：经 `readonly_admin` 测试核实为 `ErrNum=402`（非 403），AUTH-9-009 断言与该合同口径一致，并带拒绝后管理端回读确认 Token 未被删除。
