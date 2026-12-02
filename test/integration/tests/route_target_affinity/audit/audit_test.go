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

// Package route_target_affinity_audit_test 验证 route-target-affinity 单例配置的
// 操作日志契约（缺陷家族7）：成功/失败路径均产生 resource_type=target_affinity、
// resource_id=global 的 update 审计；失败审计的 before 快照取自库中存储而非
// 请求体（issue #155 纪律）。
package route_target_affinity_audit_test

import (
	"os"
	"testing"
	"time"

	"github.com/rainway-ai-gateway/ai-gateway-api/integration/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const affinityPath = "/open-api/v1/route-target-affinity"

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

// ---------- RTA-3-001 成功更新产生审计（家族7） ----------

// TestAffinity_Audit_UpdateSuccess PUT 全字段自定义 → 审计条目
// resource_type=target_affinity / resource_id=global / action=update / status=1，
// change_summary 含 before/after/diff_keys，diff_keys 精确匹配 4 个变更字段
// （ElementsMatch，禁止 Contains——幻影键不敏感，#201）。
func TestAffinity_Audit_UpdateSuccess(t *testing.T) {
	resp, err := testutil.GetClient().Put(affinityPath, map[string]interface{}{
		"enabled": true,
		"session_key": map[string]interface{}{
			"type": "header", "header_name": "X-Session-Id", "fallback": "api_key",
		},
		"binding_ttl_seconds": 300,
		"failover_reselect":   false,
	})
	require.NoError(t, err)
	testutil.AssertSuccess(t, resp)

	entry, err := testutil.WaitForOperationLog(map[string]string{
		"resource_type": "target_affinity",
		"action":        "update",
		"status":        "1",
	}, 15*time.Second)
	require.NoError(t, err, "success target_affinity/update audit not found")

	assert.Equal(t, "target_affinity", entry.ResourceType)
	assert.Equal(t, "update", entry.Action)
	assert.Equal(t, "global", entry.ResourceID, "singleton audit must carry the fixed resource id")
	assert.Equal(t, "global", entry.ResourceName)
	assert.Equal(t, float64(1), entry.Status)

	require.NotNil(t, entry.ChangeSummary, "update audit must carry change_summary")
	assert.Contains(t, entry.ChangeSummary, "before")
	assert.Contains(t, entry.ChangeSummary, "after")
	diffRaw, ok := entry.ChangeSummary["diff_keys"]
	require.True(t, ok, "update audit must carry diff_keys")
	diffKeys, ok := diffRaw.([]interface{})
	require.True(t, ok, "diff_keys should be array, got %T", diffRaw)
	got := make([]string, 0, len(diffKeys))
	for _, k := range diffKeys {
		got = append(got, k.(string))
	}
	// 相对空表默认值，4 个字段全部变更。
	assert.ElementsMatch(t,
		[]string{"enabled", "session_key", "binding_ttl_seconds", "failover_reselect"},
		got, "diff_keys must exactly match the changed fields")
}

// ---------- RTA-3-002 校验失败产生失败审计（家族7 + #155 纪律） ----------

// TestAffinity_Audit_UpdateFailure 被 422 拒绝的 PUT 也产生审计（status=2，
// error_msg 可归因）；before 快照取自库中存储（RTA-3-001 写入的 enabled=true），
// 而非请求体（enabled=false）——锁定 issue #155 纪律。
// 注意：本用例依赖 RTA-3-001 先行执行（包内源码顺序）。
func TestAffinity_Audit_UpdateFailure(t *testing.T) {
	resp, err := testutil.GetClient().Put(affinityPath, map[string]interface{}{
		"enabled":             false,
		"binding_ttl_seconds": 0,
	})
	require.NoError(t, err)
	testutil.AssertErrCode(t, resp, 422)

	entry, err := testutil.WaitForOperationLog(map[string]string{
		"resource_type": "target_affinity",
		"action":        "update",
		"status":        "2",
	}, 15*time.Second)
	require.NoError(t, err, "failed target_affinity/update audit not found")

	assert.Equal(t, "global", entry.ResourceID)
	assert.Equal(t, float64(2), entry.Status)
	assert.Contains(t, entry.ErrorMsg, "binding_ttl_seconds",
		"failed audit must carry an attributable error reason")

	require.NotNil(t, entry.ChangeSummary)
	beforeRaw, ok := entry.ChangeSummary["before"]
	require.True(t, ok, "failed audit must carry before snapshot")
	before, ok := beforeRaw.(map[string]interface{})
	require.True(t, ok, "before should be object, got %T", beforeRaw)
	// #155：before 取自库中快照（RTA-3-001 写入 enabled=true），
	// 而非被拒绝请求体中的 enabled=false。
	assert.Equal(t, true, before["enabled"],
		"before snapshot must come from storage, not the rejected request body (#155)")
}
