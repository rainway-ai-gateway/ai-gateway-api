# 设计变更：#340 创建 Token Scope 校验链对齐

## 1. 数据模型与存储变更

- **无数据模型变更**：`model/iauth.Token`、`iauth.TokenParam` 结构体不变。
- **无数据库变更**：`db_ddl.sql` / `db_ddl_sqlite.sql` 不变，`tokens.scope` 列已能存储 `"SystemReadonly"`（用户角色为 `system_admin_readonly` 时写入的正是该 Scope，`auth.md:92`）。
- **无权限模型变更**：`ScopeSystemReadonly = "SystemReadonly"`（`model/iauth/authorization.go:32`）早已存在，其鉴权行为（读放行、写拒绝、密钥脱敏）由既有 `iauth` 授权逻辑保证，不在本次改动范围内。

## 2. 请求校验链现状与问题点

`POST /open-api/v1/auth/tokens` 的参数校验分两段，串行执行于 `xreq.BindJSON`：

```
newTokenCreateParam(req)
  └─ xreq.BindJSON(req, param)                 (lib/xreq/param.go:114)
       ├─ JSONDeserializer(req, param)          解析 JSON body
       └─ validateData(data, translator)        (lib/xreq/validate.go:35)
            ├─ 1) ValidateData(data, translator) go-playground/validator struct tag 校验
            │       TokenCreateParam 标签：
            │         Name  `validate:"required,min=1"`
            │         Scope `validate:"required,oneof=System Support"`   <-- 缺陷点
            └─ 2) data.(Validator).Validate()    仅当第 1 步通过才执行
                    TokenCreateParam.Validate():
                      validate.TokenName(*p.Name)
                      validate.Scope(*p.Scope)   <-- 本就允许 SystemReadonly
```

关键机制：

1. `validateData` 先跑标签校验、再跑 `Validate()`，标签失败直接返回并翻译为中文错误（`oneof` 参数拼成 `[System Support]`）。
2. `TokenCreateParam.Validate()` 直接解引用 `*p.Name`、`*p.Scope`，其安全性依赖第 1 步的 `required` 标签先拦截 `nil`（字段缺省或 JSON `null`）。因此 **`Scope` 标签上的 `required` 必须保留**，只去掉 `oneof`。
3. 既有单测 `TestTokenCreateParamValidate` 直接调用 `param.Validate()`，跳过了第 1 步，因此既无法发现 `oneof` 误拒，也无法发现 `required` 被删导致的空指针风险。补充单测必须有一条路径覆盖第 1 步标签校验。

## 3. 核心代码改动点

仅改一个文件的一个 tag（最小改动原则）：

文件：`endpoints/openapi_v1/auth/token_create.go`（L37）

```diff
 type TokenCreateParam struct {
 	Name  *string `json:"name" validate:"required,min=1"`
-	Scope *string `json:"scope" validate:"required,oneof=System Support"`
+	Scope *string `json:"scope" validate:"required"`
 }
```

不改动的部分及理由：

- `TokenCreateParam.Validate()`：保持调用 `validate.TokenName` 和 `validate.Scope`，作为唯一枚举事实来源。
- `lib/validate/validate.go`：`Scope()` 实现已正确，不改。
- `model/iauth` / `storage/rdb`：业务与存储链路对 `Scope` 字符串透传处理，`CreateToken` 落库逻辑不变。
- 其他 Token 接口：创建后 Token 的 Scope 无更新接口（`token_update` 不存在），同族接口仅有 list/detail/delete，均不接收 `scope` 入参，无对称性遗漏面。

## 4. 配置映射关系与数据面影响

- 无 OpenAPI → InnerAPI 配置导出映射变化：Token 鉴权走管理面/认证机制既有链路，本次不触及 `model/imods`、InnerAPI export 或 BFE 配置格式。
- 对数据面（BFE）影响：无。Token Scope 属于控制面管理权限范畴。

## 5. 测试设计要点（衔接 Phase 5 / Phase 6）

- 单元测试（`endpoints/openapi_v1/auth/validator_test.go`）：
  - `TestTokenCreateParamValidate` 补 `SystemReadonly`、`Support`、空字符串用例。
  - 新增覆盖 `newTokenCreateParam`（走完整 `xreq.BindJSON`）的表驱动测试：三个合法 scope 全部通过；非法 scope、缺 scope、`scope: null`、空串、非法 name 全部返回错误且不 panic。构造请求用 `httptest.NewRequest(http.MethodPost, "/open-api/v1/auth/tokens", strings.NewReader(body))` 即可，无需启动服务或 DB。
- 集成测试（Phase 6 先更新 `test/integration/tests/auth/design.md`，Phase 7 更新 `create_token/create_token_test.go`）：
  - 按 `ai-gateway-api-integration-test-design` 清单核对：
    - 正向：`SystemReadonly` 创建返回 200，并回读列表/详情确认落库 `scope == "SystemReadonly"` 且通过 `TokenSchema`。
    - 负向零变更：非法 `scope` 返回 422 后，调 Token 列表/详情接口确认**未产生新 Token 记录**（清单第 3 项「回读零变更」）。
    - 功能语义（AUTH-9-009）：用复制出的独立 client（`c := *testutil.GetClient()` 后设 `Token=""`、`Headers={"Authorization": "Token <新Token值>"}`，不污染全局 client；注意 `testutil.Client` 默认把 `Token` 字段拼成 `Bearer `，而服务端 Token 认证方案为 `Token `）携带新 `SystemReadonly` Token 调详情接口断言读放行（200），再尝试 DELETE 自身断言写拒绝（`ErrNum=402`，与 `readonly_admin` 口径一致），随后管理端回读确认记录未被删除（拒绝后零变更）。
