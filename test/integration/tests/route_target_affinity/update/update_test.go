// Copyright(c) 2026 The Rainway AI Gateway (壬远AI网关) Authors.
//
//Licensed under the Apache License, Version 2.0 (the "License");
//you may not use this file except in compliance with the License.
//You may obtain a copy of the License at
//
//http://www.apache.org/licenses/LICENSE-2.0
//
//Unless required by applicable law or agreed to in writing, software
//distributed under the License is distributed on an "AS IS" BASIS,
//WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
//See the License for the specific language governing permissions and
//limitations under the License.

package route_target_affinity_update_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/rainway-ai-gateway/ai-gateway-api/integration/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	affinityPath = "/open-api/v1/route-target-affinity"

	defaultSessionKeyType     = "api_key"
	defaultSessionKeyHeader   = ""
	defaultSessionKeyFallback = "none"
	defaultBindingTTLSeconds  = 600

	// 响应恒为 4 顶层键（无时间戳形态），session_key 恒为 3 子键。
	affinityTopKeyNum   = 4
	sessionKeySubKeyNum = 3
)

var sm *testutil.ServerManager

func TestMain(m *testing.M) {
	var err error
	sm, err = testutil.StartServer()
	if err != nil {
		panic("failed to start server: " + err.Error())
	}
	code := m.Run()
	sm.Shutdown()
	os.Exit(code)
}

// ---------- helpers ----------

func putAffinity(t *testing.T, body map[string]interface{}) *testutil.APIResponse {
	t.Helper()
	resp, err := testutil.GetClient().Put(affinityPath, body)
	require.NoError(t, err)
	return resp
}

func putAffinityOK(t *testing.T, body map[string]interface{}) *testutil.APIResponse {
	t.Helper()
	resp := putAffinity(t, body)
	testutil.AssertSuccess(t, resp)
	return resp
}

func getAffinity(t *testing.T) *testutil.APIResponse {
	t.Helper()
	resp, err := testutil.GetClient().Get(affinityPath)
	require.NoError(t, err)
	testutil.AssertSuccess(t, resp)
	return resp
}

// affinitySnapshot 取当前配置全量快照，用于拒绝后零变更断言。
func affinitySnapshot(t *testing.T) map[string]interface{} {
	t.Helper()
	var data map[string]interface{}
	require.NoError(t, json.Unmarshal(getAffinity(t).Data, &data))
	return data
}

func keysOf(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// assertAffinityValues 断言配置对象的四个业务字段取值（session_key 逐子键）。
func assertAffinityValues(t *testing.T, data map[string]interface{},
	enabled bool, skType, headerName, fallback string, ttl int, failover bool) {
	t.Helper()

	enabledRaw, ok := data["enabled"]
	require.True(t, ok, "enabled must be present")
	enabledVal, ok := enabledRaw.(bool)
	require.True(t, ok, "enabled should be bool, got %T", enabledRaw)
	assert.Equal(t, enabled, enabledVal, "enabled")

	skRaw, ok := data["session_key"]
	require.True(t, ok, "session_key must be present")
	sk, ok := skRaw.(map[string]interface{})
	require.True(t, ok, "session_key should be object, got %T", skRaw)
	assert.Equal(t, skType, sk["type"], "session_key.type")
	assert.Equal(t, headerName, sk["header_name"], "session_key.header_name")
	assert.Equal(t, fallback, sk["fallback"], "session_key.fallback")

	ttlRaw, ok := data["binding_ttl_seconds"]
	require.True(t, ok, "binding_ttl_seconds must be present")
	ttlVal, ok := ttlRaw.(float64)
	require.True(t, ok, "binding_ttl_seconds should be number, got %T", ttlRaw)
	assert.Equal(t, float64(ttl), ttlVal, "binding_ttl_seconds")

	failoverRaw, ok := data["failover_reselect"]
	require.True(t, ok, "failover_reselect must be present")
	failoverVal, ok := failoverRaw.(bool)
	require.True(t, ok, "failover_reselect should be bool, got %T", failoverRaw)
	assert.Equal(t, failover, failoverVal, "failover_reselect")
}

// assertAffinityKeySets 断言响应键集合：顶层恰 4 键（无时间戳），session_key 恰 3 子键。
func assertAffinityKeySets(t *testing.T, data map[string]interface{}) {
	t.Helper()
	assert.ElementsMatch(t,
		[]string{"enabled", "session_key", "binding_ttl_seconds", "failover_reselect"},
		keysOf(data), "top-level keys")
	sk, ok := data["session_key"].(map[string]interface{})
	require.True(t, ok, "session_key should be object")
	assert.ElementsMatch(t, []string{"type", "header_name", "fallback"}, keysOf(sk),
		"session_key sub keys")
}

// ---------- RTA-1-001 全字段自定义 ----------

// TestAffinity_Update_FullParams PUT 全字段自定义值 → 200，响应四字段精确回显；
// GET 回读逐字段一致。
func TestAffinity_Update_FullParams(t *testing.T) {
	resp := putAffinityOK(t, map[string]interface{}{
		"enabled": true,
		"session_key": map[string]interface{}{
			"type": "header", "header_name": "X-Session-Id", "fallback": "api_key",
		},
		"binding_ttl_seconds": 300,
		"failover_reselect":   false,
	})

	var data map[string]interface{}
	require.NoError(t, json.Unmarshal(resp.Data, &data))
	assertAffinityValues(t, data, true, "header", "X-Session-Id", "api_key", 300, false)
	assertAffinityKeySets(t, data)

	get := getAffinity(t)
	var getData map[string]interface{}
	require.NoError(t, json.Unmarshal(get.Data, &getData))
	assert.Equal(t, data, getData, "GET read-back must equal PUT response field-by-field")
}

// ---------- RTA-1-002 部分字段省略 → 回落默认（全对象 upsert 语义） ----------

// TestAffinity_Update_PartialFieldsFallBack 验证省略字段按文档默认值回落，
// 且为整行覆盖（上次写入的自定义值不保留）。
func TestAffinity_Update_PartialFieldsFallBack(t *testing.T) {
	t.Run("only enabled keeps other defaults", func(t *testing.T) {
		resp := putAffinityOK(t, map[string]interface{}{"enabled": true})
		var data map[string]interface{}
		require.NoError(t, json.Unmarshal(resp.Data, &data))
		assertAffinityValues(t, data, true,
			defaultSessionKeyType, defaultSessionKeyHeader, defaultSessionKeyFallback,
			defaultBindingTTLSeconds, true)
	})

	t.Run("only session_key.type resets prior custom values", func(t *testing.T) {
		// 上次写入 enabled=true；本次仅提交 session_key.type → enabled 回落
		// 默认 false（整行覆盖非合并），session_key 内部省略字段各自补默认。
		resp := putAffinityOK(t, map[string]interface{}{
			"session_key": map[string]interface{}{"type": "ip"},
		})
		var data map[string]interface{}
		require.NoError(t, json.Unmarshal(resp.Data, &data))
		assertAffinityValues(t, data, false, "ip", "", "none", defaultBindingTTLSeconds, true)
	})

	t.Run("empty body all defaults", func(t *testing.T) {
		resp := putAffinityOK(t, map[string]interface{}{})
		var data map[string]interface{}
		require.NoError(t, json.Unmarshal(resp.Data, &data))
		assertAffinityValues(t, data, false,
			defaultSessionKeyType, defaultSessionKeyHeader, defaultSessionKeyFallback,
			defaultBindingTTLSeconds, true)
		assertAffinityKeySets(t, data)
	})
}

// ---------- RTA-1-003 422 边界矩阵 + 校验失败设置不变 ----------

// TestAffinity_Update_InvalidValueMatrix 表驱动覆盖枚举非法、header 条件必填、
// 头名格式、TTL 越界与 JSON 类型错；每个负向后 GET 零变更。
func TestAffinity_Update_InvalidValueMatrix(t *testing.T) {
	// 先落一个合法基线，使"设置不变"断言有判别力。
	putAffinityOK(t, map[string]interface{}{
		"enabled": true,
		"session_key": map[string]interface{}{
			"type": "header", "header_name": "X-Trace-Id", "fallback": "ip",
		},
		"binding_ttl_seconds": 120,
		"failover_reselect":   false,
	})
	before := affinitySnapshot(t)

	tests := []struct {
		name string
		body map[string]interface{}
		// want 为错误消息归因子串（家族4）；JSON 类型错由 BindJSON 兜底、
		// 消息不含字段名，留空跳过归因断言。
		want string
	}{
		{"type unknown", map[string]interface{}{"session_key": map[string]interface{}{"type": "foo"}}, "session_key.type"},
		{"type upper case", map[string]interface{}{"session_key": map[string]interface{}{"type": "Header"}}, "session_key.type"},
		{"fallback unknown", map[string]interface{}{"session_key": map[string]interface{}{"fallback": "xx"}}, "session_key.fallback"},
		{"header type missing name", map[string]interface{}{"session_key": map[string]interface{}{"type": "header"}}, "header_name"},
		{"header type empty name", map[string]interface{}{"session_key": map[string]interface{}{"type": "header", "header_name": ""}}, "header_name"},
		{"header name with space", map[string]interface{}{"session_key": map[string]interface{}{"type": "api_key", "header_name": "X Session"}}, "header_name"},
		{"header name hyphen edges", map[string]interface{}{"session_key": map[string]interface{}{"type": "api_key", "header_name": "-foo-"}}, "header_name"},
		{"header name too long", map[string]interface{}{"session_key": map[string]interface{}{"type": "api_key", "header_name": strings.Repeat("a", 65)}}, "header_name"},
		{"ttl explicit zero", map[string]interface{}{"binding_ttl_seconds": 0}, "binding_ttl_seconds"},
		{"ttl above max", map[string]interface{}{"binding_ttl_seconds": 86401}, "binding_ttl_seconds"},
		{"ttl wrong type", map[string]interface{}{"binding_ttl_seconds": "abc"}, ""},
		{"enabled wrong type", map[string]interface{}{"enabled": "yes"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := putAffinity(t, tt.body)
			// 错误码语义（家族7）：管理写操作只允许 2xx/4xx，500 即缺陷。
			require.NotEqual(t, 500, resp.ErrNum, "write op must never return 500")
			testutil.AssertErrCode(t, resp, 422)
			if tt.want != "" {
				assert.Contains(t, resp.ErrMsg, tt.want,
					"error message must be attributable to the offending field (家族4)")
			}

			assert.Equal(t, before, affinitySnapshot(t),
				"rejected PUT must leave config unchanged (家族3)")
		})
	}
}

// ---------- RTA-1-004 边界正值（家族4 边界±1） ----------

// TestAffinity_Update_BoundaryValues 验证合法边界：ttl∈{1,86400}、type∈{ip,header}、
// 非 header 类型的空头名与合法非空头名，均 200 且回读一致。
func TestAffinity_Update_BoundaryValues(t *testing.T) {
	boundaryCases := []struct {
		name        string
		body        map[string]interface{}
		wantEnabled bool
		wantType    string
		wantHeader  string
		wantFallbk  string
		wantTTL     int
		wantFailovr bool
	}{
		{"ttl lower bound",
			map[string]interface{}{"binding_ttl_seconds": 1},
			false, defaultSessionKeyType, "", defaultSessionKeyFallback, 1, true},
		{"ttl upper bound",
			map[string]interface{}{"binding_ttl_seconds": 86400},
			false, defaultSessionKeyType, "", defaultSessionKeyFallback, 86400, true},
		{"type ip with fallback ip",
			map[string]interface{}{"session_key": map[string]interface{}{"type": "ip", "fallback": "ip"}},
			false, "ip", "", "ip", defaultBindingTTLSeconds, true},
		{"header minimal valid name",
			map[string]interface{}{"session_key": map[string]interface{}{"type": "header", "header_name": "A1"}},
			false, "header", "A1", defaultSessionKeyFallback, defaultBindingTTLSeconds, true},
		{"non-header empty name allowed",
			map[string]interface{}{"session_key": map[string]interface{}{"type": "api_key", "header_name": ""}},
			false, "api_key", "", defaultSessionKeyFallback, defaultBindingTTLSeconds, true},
		{"non-header valid name allowed",
			map[string]interface{}{"session_key": map[string]interface{}{"type": "api_key", "header_name": "X-Session-Id"}},
			false, "api_key", "X-Session-Id", defaultSessionKeyFallback, defaultBindingTTLSeconds, true},
	}
	for _, tt := range boundaryCases {
		t.Run(tt.name, func(t *testing.T) {
			resp := putAffinityOK(t, tt.body)
			var data map[string]interface{}
			require.NoError(t, json.Unmarshal(resp.Data, &data))
			assertAffinityValues(t, data, tt.wantEnabled, tt.wantType, tt.wantHeader,
				tt.wantFallbk, tt.wantTTL, tt.wantFailovr)

			get := getAffinity(t)
			var getData map[string]interface{}
			require.NoError(t, json.Unmarshal(get.Data, &getData))
			assertAffinityValues(t, getData, tt.wantEnabled, tt.wantType, tt.wantHeader,
				tt.wantFallbk, tt.wantTTL, tt.wantFailovr)
		})
	}
}

// ---------- RTA-1-005 非法 JSON ----------

func TestAffinity_Update_InvalidJSON(t *testing.T) {
	before := affinitySnapshot(t)
	resp, err := testutil.GetClient().RawBody("PUT", affinityPath, "not-json", "application/json")
	require.NoError(t, err)
	testutil.AssertErrCode(t, resp, 422)
	assert.Equal(t, before, affinitySnapshot(t), "malformed body must leave config unchanged")
}
