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

package innerapi_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/rainway-ai-gateway/ai-gateway-api/integration/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func TestInnerAPI_AiRoute(t *testing.T) {
	// 准备 global route
	_, err := testutil.GetClient().Put("/open-api/v1/global-route-rules", map[string]interface{}{
		"rules": []interface{}{
			map[string]interface{}{
				"name":      "global-default",
				"Cond":      "default_t()",
				"targets":   []interface{}{map[string]interface{}{"ClusterName": "cluster_global", "Weight": 100}},
				"fallbacks": []interface{}{},
			},
		},
	})
	if err != nil {
		t.Fatalf("setup global route failed: %v", err)
	}

	apiKeyID, err := testutil.CreateAPIKey("ai-route-key", "")
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}
	_, err = testutil.GetClient().Patch("/open-api/v1/api-keys/"+apiKeyID, map[string]interface{}{
		"route_rules": map[string]interface{}{
			"enabled": true,
			"rules": []interface{}{
				map[string]interface{}{
					"name":    "default",
					"Cond":    "default_t()",
					"targets": []interface{}{map[string]interface{}{"ClusterName": "cluster1", "Weight": 100}},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	t.Run("IN-9-001 导出 ai-route", func(t *testing.T) {
		resp, err := testutil.GetClient().Get("/inner-api/v1/configs/ai-route")
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		testutil.AssertSuccess(t, resp)
		testutil.AssertDataNotEmpty(t, resp)
		testutil.AssertDataFieldNotEmpty(t, resp, "Version")
		testutil.AssertDataFieldNotEmpty(t, resp, "RouteRules")
		testutil.AssertDataFieldNotEmpty(t, resp, "ApikeyRouteTableBindings")
	})

	t.Run("IN-9-002 ai-route 未启用路由表不导出", func(t *testing.T) {
		// 该用例需要禁用所有路由表，会影响其他测试，跳过
		t.Skip("requires disabling all route tables")
	})

	t.Cleanup(func() {
		testutil.DeleteAPIKey(apiKeyID)
	})
}

// ---------- TargetAffinity 顶层块（恒导出 + 版本流） ----------

const (
	routeTargetAffinityPath = "/open-api/v1/route-target-affinity"
	aiRouteExportPath       = "/inner-api/v1/configs/ai-route"
)

// exportTargetAffinityConf 为 ai_route.data 导出顶层 TargetAffinity 块
// （大写驼峰，InnerAPI→BFE 命名例外；恒导出，空表时取默认值）。
type exportTargetAffinityConf struct {
	Enabled            bool   `json:"Enabled"`
	SessionKeyType     string `json:"SessionKeyType"`
	SessionKeyHeader   string `json:"SessionKeyHeader"`
	SessionKeyFallback string `json:"SessionKeyFallback"`
	BindingTTLSeconds  int    `json:"BindingTTLSeconds"`
	FailoverReselect   bool   `json:"FailoverReselect"`
}

type aiRouteExportData struct {
	Version        string                    `json:"Version"`
	TargetAffinity *exportTargetAffinityConf `json:"TargetAffinity"`
}

// exportAIRoute 首拉 ai-route 导出（Data 必须非 null）并解析。
func exportAIRoute(t *testing.T) *aiRouteExportData {
	t.Helper()
	resp, err := testutil.GetClient().Get(aiRouteExportPath)
	require.NoError(t, err)
	testutil.AssertSuccess(t, resp)
	testutil.AssertDataNotEmpty(t, resp)
	var data aiRouteExportData
	require.NoError(t, json.Unmarshal(resp.Data, &data))
	require.NotEmpty(t, data.Version)
	return &data
}

func putTargetAffinityOK(t *testing.T, body map[string]interface{}) {
	t.Helper()
	resp, err := testutil.GetClient().Put(routeTargetAffinityPath, body)
	require.NoError(t, err)
	testutil.AssertSuccess(t, resp)
}

// TestInnerAPI_AiRoute_TargetAffinity 验证 TargetAffinity 顶层块的恒导出、
// 版本流与幂等（与 ai_cache Semantic 块同模式）。子用例按源码顺序串行执行。
func TestInnerAPI_AiRoute_TargetAffinity(t *testing.T) {
	t.Run("IN-9-003 空表恒导出默认值对象", func(t *testing.T) {
		// 本包此前的用例不触碰亲和配置，此处设置表必为空。
		data := exportAIRoute(t)
		require.NotNil(t, data.TargetAffinity, "TargetAffinity block must always be exported")
		assert.False(t, data.TargetAffinity.Enabled)
		assert.Equal(t, "api_key", data.TargetAffinity.SessionKeyType)
		assert.Equal(t, "", data.TargetAffinity.SessionKeyHeader)
		assert.Equal(t, "none", data.TargetAffinity.SessionKeyFallback)
		assert.Equal(t, 600, data.TargetAffinity.BindingTTLSeconds)
		assert.True(t, data.TargetAffinity.FailoverReselect)
	})

	t.Run("IN-9-004 PUT 配置驱动导出版本变化且字段生效", func(t *testing.T) {
		v1 := exportAIRoute(t).Version

		putTargetAffinityOK(t, map[string]interface{}{
			"enabled": true,
			"session_key": map[string]interface{}{
				"type": "header", "header_name": "X-Session-Id", "fallback": "api_key",
			},
			"binding_ttl_seconds": 300,
			"failover_reselect":   false,
		})

		data := exportAIRoute(t)
		assert.NotEqual(t, v1, data.Version, "config change must bump export version")
		require.NotNil(t, data.TargetAffinity)
		assert.True(t, data.TargetAffinity.Enabled)
		assert.Equal(t, "header", data.TargetAffinity.SessionKeyType)
		assert.Equal(t, "X-Session-Id", data.TargetAffinity.SessionKeyHeader)
		assert.Equal(t, "api_key", data.TargetAffinity.SessionKeyFallback)
		assert.Equal(t, 300, data.TargetAffinity.BindingTTLSeconds)
		assert.False(t, data.TargetAffinity.FailoverReselect)
	})

	t.Run("IN-9-005 重复保存相同内容版本幂等", func(t *testing.T) {
		v1 := exportAIRoute(t).Version

		// 重复 PUT 与 IN-9-004 完全相同的内容 → 导出内容不变 → 版本不变。
		putTargetAffinityOK(t, map[string]interface{}{
			"enabled": true,
			"session_key": map[string]interface{}{
				"type": "header", "header_name": "X-Session-Id", "fallback": "api_key",
			},
			"binding_ttl_seconds": 300,
			"failover_reselect":   false,
		})

		data := exportAIRoute(t)
		assert.Equal(t, v1, data.Version, "re-saving identical config must keep the same version")
	})

	t.Run("IN-9-006 被拒绝的配置不泄漏进导出（家族4）", func(t *testing.T) {
		// 快照当前导出（承接 IN-9-004 写入的合法配置）。
		before := exportAIRoute(t)

		// 非法 PUT（ttl 显式 0 越界）→ 422。
		resp, err := testutil.GetClient().Put(routeTargetAffinityPath, map[string]interface{}{
			"enabled":             false,
			"binding_ttl_seconds": 0,
		})
		require.NoError(t, err)
		testutil.AssertErrCode(t, resp, 422)

		// 导出零变化：Version 不变、TargetAffinity 块逐字段一致——
		// 被拒绝的配置不得出现在 InnerAPI 导出产物中。
		after := exportAIRoute(t)
		assert.Equal(t, before.Version, after.Version,
			"rejected PUT must not bump export version (防泄漏)")
		assert.Equal(t, before.TargetAffinity, after.TargetAffinity,
			"rejected config must not leak into the export")
	})
}
