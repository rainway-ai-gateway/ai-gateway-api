# /route-target-affinity

## 1. 数据模型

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

**字段说明**

| 字段 | 类型 | 必填 | 默认值 | 说明 | 合法性条件 |
|------|------|------|--------|------|------------|
| `enabled` | bool | N | `false` | 是否启用多 target 亲和；缺省/false = 现状逐请求加权随机 | 非必填 |
| `session_key` | object | N | `{"type":"api_key","header_name":"","fallback":"none"}` | 会话标识提取规则；整体缺省时取默认值 | - |
| `session_key.type` | string | N | `"api_key"` | 会话标识来源 | 仅 `header` / `api_key` / `ip`；其他值 422 |
| `session_key.header_name` | string | 条件必填 | `""` | 请求头名称；`type=header` 时必填 | `type=header` 时：非空，且为合法 HTTP 头名（`[A-Za-z0-9-]`，不以 `-` 开头/结尾）；`type≠header` 时可为空，非空仍须为合法头名（格式非法 → 422），运行时忽略 |
| `session_key.fallback` | string | N | `"none"` | 首选来源取不到时的回退来源 | 仅 `api_key` / `ip` / `none`；其他值 422 |
| `binding_ttl_seconds` | int | N | `600` | 会话绑定 TTL（秒），滑动续期 | 整数，[1, 86400]；越界或非整数 422 |
| `failover_reselect` | bool | N | `true` | 首选 target 被惩罚/摘除时，是否删除本会话绑定并重新选址 | 非必填 |

**默认值口径**：所有字段均有默认值，PUT 未传即补默认（对齐 `/global-route-rules` 的 `enabled` 默认值先例）；传了 `session_key` 对象但漏传内部字段时，内部字段各自补默认，不做 422。

**语义边界**：`enabled=true` 对**所有路由规则**生效，但仅作用于命中规则中 **target 数 ≥ 2** 的请求；单 target 规则零开销。调度语义（Redis 绑定/惩罚/fail-open）由 BFE 数据面实现，本接口仅承载配置与导出。

**公共类型引用**

| 字段 | 公共类型 | 说明 |
|------|----------|------|
| - | - | 本接口无公共类型引用 |

---

## 2. 接口清单

### 2.1 更新 Target 亲和全局配置

**基本信息**

| 项目 | 值 | 说明 |
| - | - | - |
| 含义 | 全量更新 Target 亲和全局配置（单例资源，upsert 语义） | - |
| 端点 | /route-target-affinity | - |
| 版本 | v1 | - |
| method | PUT | - |

**输入参数（Body）**

字段同 §1 数据模型，全部非必填（均有默认值）。

**HTTP BODY 参数示例**

```json
{
  "enabled": true,
  "session_key": {
    "type": "header",
    "header_name": "X-Session-Id",
    "fallback": "api_key"
  },
  "binding_ttl_seconds": 600,
  "failover_reselect": true
}
```

**执行逻辑**

1. 解析 Body；Body 非合法 JSON 或字段类型错误 → 422
2. 字段级校验（见 §1 合法性条件），违反 → 422 `Param Illegal`，错误信息指明字段
3. 未传字段补默认值（§1 默认值列）
4. 在持久化存储中单例 upsert（固定主键行；已存在则整体替换 `config` 内容）
5. 记录操作日志（`resource_type=target_affinity`，`resource_id=global`，`action=update`，快照为全字段 map）
6. 返回结果（Data 为**生效后的完整配置**，即补默认值后的回读）

> **版本生效说明**：本接口不主动触发下发；配置经下一次 InnerAPI 导出的版本机制（导出内容 md5）生效并被 conf-agent 拉取。重复提交相同内容 → 导出版本不变（幂等）。

**返回数据（Data 内容）**

字段同 §1 数据模型（生效值）。

**成功返回示例**

```json
{
    "ErrNum": 200,
    "ErrMsg": "success",
    "Data": {
        "enabled": true,
        "session_key": {
            "type": "header",
            "header_name": "X-Session-Id",
            "fallback": "api_key"
        },
        "binding_ttl_seconds": 600,
        "failover_reselect": true
    }
}
```

**典型错误**

| 场景 | ErrNum | 说明 |
|------|--------|------|
| `session_key.type="foo"` | 422 | 枚举非法 |
| `type=header` 且 `header_name=""` | 422 | 条件必填缺失 |
| `header_name` 非空但格式非法（如 `X Session`、`-foo-`） | 422 | 头名格式非法（`type` 任意取值均校验格式） |
| `binding_ttl_seconds=0` / `90000` / `"abc"` | 422 | 越界/类型错（未传才补默认 600；显式 `0` 属越界） |
| 未带 Token / Token 无效 | 401 | 沿用统一鉴权 |

**不适用错误码**：404（upsert 语义，无"不存在"）；555/556（单例资源，无重名/重复概念）。

---

### 2.2 查询 Target 亲和全局配置

**基本信息**

| 项目 | 值 | 说明 |
| - | - | - |
| 含义 | 查询 Target 亲和全局配置 | - |
| 端点 | /route-target-affinity | - |
| 版本 | v1 | - |
| method | GET | - |

**执行逻辑**

1. 读取单例记录
2. **空表 = 默认值**：记录不存在时由 manager 以默认值对象返回（`enabled=false`，其余字段取 §1 默认值）；默认值常量定义在 model 层，不预置默认数据行（对齐 `ai_cache_semantic_settings` / `ai_context_settings` 单例设置模式；"仅记录被异常删除时 Data 为 null"**不适用**——本资源为空表即默认，不存在删除态）

**返回数据（Data 内容）**

字段同 §1 数据模型。

**成功返回示例**

```json
{
    "ErrNum": 200,
    "ErrMsg": "success",
    "Data": {
        "enabled": false,
        "session_key": {
            "type": "api_key",
            "header_name": "",
            "fallback": "none"
        },
        "binding_ttl_seconds": 600,
        "failover_reselect": true
    }
}
```

---

## 3. 权限与兼容性

- **权限**：与 `/global-route-rules` 同级（Token 鉴权，不额外加管理员限制）。
- **BFE 兼容**：导出字段 `TargetAffinity` 为 InnerAPI→BFE 大写例外命名（同 `Version`/`RouteRules` 先例）；旧版 BFE 忽略未知顶层字段，滚动升级无顺序要求。
- **恒导出与一次性版本跳变**：`TargetAffinity` 块**恒导出**（默认值对象承载，生成器无分支）；存量部署升级后首次导出即含新顶层键 → md5 变化 → 产生一个新版本被 conf-agent 拉取（旧 BFE 忽略未知字段，无行为影响）。此后重复保存相同内容不再产生新版本（幂等）。
- **回滚**：`enabled=false` 保存后即恢复加权随机；控制面回滚后导出不再含该字段（md5 变化产生新版本，BFE 按缺省关闭）。
