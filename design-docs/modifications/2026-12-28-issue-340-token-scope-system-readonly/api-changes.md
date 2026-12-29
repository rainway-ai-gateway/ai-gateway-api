# 接口变更说明：#340 创建 Token 支持 Scope `SystemReadonly`

## 1. 结论

- **无接口新增/删除，无请求/响应字段名或类型变更，OpenAPI 契约文本（`auth.md`）无需修改**。
- 本次只修正服务端实现对既有契约的执行偏差：`POST /open-api/v1/auth/tokens` 的 `scope` 字段在契约中本就允许 `System`、`SystemReadonly`、`Support` 三个枚举值，实现层的 struct tag `oneof=System Support` 误将 `SystemReadonly` 拦截在外。
- InnerAPI 无变更，无 InnerAPI 导出字段或格式变化。

## 2. 接口与字段校验规则

接口：`POST /open-api/v1/auth/tokens`（创建 Token）

| 字段 | 类型 | 必填 | 默认值 | 合法取值 / 校验规则 |
|------|------|------|--------|---------------------|
| `name` | string | 是 | 无 | 非空（`required,min=1`），且通过 `validate.TokenName`（字符集、长度、非保留名 `default`、首尾非 `.`/`-` 等既有规则，均不变） |
| `scope` | string | 是 | 无（无服务端默认值，缺省/null/空串均拒绝） | 枚举值：`System`、`SystemReadonly`、`Support`（修复后统一由 `validate.Scope` 校验） |

## 3. 请求/响应示例

### 3.1 创建只读系统管理 Token（修复前失败、修复后成功）

请求：

```json
{
  "name": "readonly-token",
  "scope": "SystemReadonly"
}
```

修复前响应（业务错误码 `ErrNum=422`）：

```json
{
  "ErrNum": 422,
  "ErrMsg": "参数非法，Scope必须是[System Support]中的一个"
}
```

修复后响应（外层信封由 `lib/xreq/result.go` 的 `Render` 生成：`Code` 默认置为 200，`ErrMsg` 默认 `"success"`，`Data` 为业务返回体）：

```json
{
  "ErrNum": 200,
  "ErrMsg": "success",
  "Data": {
    "token": "<generated-token-string>"
  }
}
```

### 3.2 非法 scope（修复前后均拒绝）

请求：

```json
{
  "name": "bad-scope-token",
  "scope": "Product"
}
```

修复前后 `ErrNum` 均为 `422`（`PARAM` 参数错误，经 i18n 映射中文前缀为「参数非法」），`ErrMsg` 正文分别为：

- 修复前：`Scope必须是[System Support]中的一个`（完整形如 `参数非法，Scope必须是[System Support]中的一个`）
- 修复后：`scope must be System, SystemReadonly or Support`（来自 `validate.Scope()`）

> 集成测试断言口径：沿用 `create_token_test.go` 既有写法断言 `resp.ErrNum`（200 或 422）；如需断言错误归因，检查 `ErrMsg` 包含 `scope` 或 `SystemReadonly`，不断言完整中文字符串（避免受 i18n 语言包影响）。

## 4. 行为对照表

| `scope` 入参 | 修复前 `ErrNum` | 修复后 `ErrNum` | 说明 |
|--------------|-----------------|-----------------|------|
| `System` | 200 | 200 | 不变 |
| `Support` | 200 | 200 | 不变 |
| `SystemReadonly` | 422（误拒） | 200（放行） | 本次修复目标；权限语义遵循 `auth.md`（读类放行、密钥脱敏、写类拒绝） |
| `Product` / `Other` 等其他值 | 422 | 422 | 仍拒绝，仅错误文案变化 |
| 字段缺省 / `null` | 422 | 422 | `required` 标签拦截 |
| `""`（空字符串） | 422 | 422 | 由 `validate.Scope` 拦截 |

## 5. 文档同步核对

- `design-docs/api-define/OpenAPI接口定义/auth.md`：L37、L47-L50、L352 已明确写出 `System` / `SystemReadonly` / `Support` 三值枚举与只读权限语义，**与修复后行为一致，Phase 2 无需修改**。
- `test/integration/tests/schema/openapi/auth.go`：`TokenSchema` 的 `scope` 枚举已为 `["System", "SystemReadonly", "Support"]`，Phase 8 核对即可，无需改动。
