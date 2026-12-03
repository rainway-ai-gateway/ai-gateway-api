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

package route_target_affinity_get_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/rainway-ai-gateway/ai-gateway-api/integration/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const affinityPath = "/open-api/v1/route-target-affinity"

// defaultAffinityTopKeys 为配置对象的精确顶层键集合（本资源无时间戳字段）。
var defaultAffinityTopKeys = []string{"enabled", "session_key", "binding_ttl_seconds", "failover_reselect"}

var defaultSessionKeyKeys = []string{"type", "header_name", "fallback"}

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

func getAffinity(t *testing.T) *testutil.APIResponse {
	t.Helper()
	resp, err := testutil.GetClient().Get(affinityPath)
	require.NoError(t, err)
	testutil.AssertSuccess(t, resp)
	return resp
}

func keysOf(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// ---------- RTA-2-001 空表 GET 返回默认值对象 ----------

// TestAffinity_Get_EmptyDefaults 验证配置行不存在时 GET 返回 200 默认值对象
// （enabled=false / type=api_key / header_name="" / fallback=none / ttl=600 /
// failover_reselect=true），顶层恰 4 键、session_key 恰 3 子键——单例资源空表
// 非 404。
// 注意：本用例依赖包内源码顺序最先执行（本包唯一写操作在 RTA-2-002）。
func TestAffinity_Get_EmptyDefaults(t *testing.T) {
	resp := getAffinity(t)

	var data map[string]interface{}
	require.NoError(t, json.Unmarshal(resp.Data, &data))

	assert.ElementsMatch(t, defaultAffinityTopKeys, keysOf(data),
		"default affinity object must carry exactly the 4 fields")
	sk, ok := data["session_key"].(map[string]interface{})
	require.True(t, ok, "session_key should be object, got %T", data["session_key"])
	assert.ElementsMatch(t, defaultSessionKeyKeys, keysOf(sk),
		"session_key must carry exactly the 3 sub keys")

	assert.Equal(t, false, data["enabled"])
	assert.Equal(t, "api_key", sk["type"])
	assert.Equal(t, "", sk["header_name"])
	assert.Equal(t, "none", sk["fallback"])
	assert.Equal(t, float64(600), data["binding_ttl_seconds"])
	assert.Equal(t, true, data["failover_reselect"])
}

// ---------- RTA-2-002 PUT 自定义后 GET 回读一致 ----------

func TestAffinity_Get_ReadBack(t *testing.T) {
	put, err := testutil.GetClient().Put(affinityPath, map[string]interface{}{
		"enabled": true,
		"session_key": map[string]interface{}{
			"type": "header", "header_name": "X-Trace-Id", "fallback": "ip",
		},
		"binding_ttl_seconds": 120,
		"failover_reselect":   false,
	})
	require.NoError(t, err)
	testutil.AssertSuccess(t, put)

	get := getAffinity(t)
	var getData map[string]interface{}
	require.NoError(t, json.Unmarshal(get.Data, &getData))

	assert.Equal(t, true, getData["enabled"])
	sk, ok := getData["session_key"].(map[string]interface{})
	require.True(t, ok, "session_key should be object")
	assert.Equal(t, "header", sk["type"])
	assert.Equal(t, "X-Trace-Id", sk["header_name"])
	assert.Equal(t, "ip", sk["fallback"])
	assert.Equal(t, float64(120), getData["binding_ttl_seconds"])
	assert.Equal(t, false, getData["failover_reselect"])

	// PUT 响应与 GET 回读逐字段一致（家族1 往返）。
	var putData map[string]interface{}
	require.NoError(t, json.Unmarshal(put.Data, &putData))
	assert.Equal(t, putData, getData)
}
