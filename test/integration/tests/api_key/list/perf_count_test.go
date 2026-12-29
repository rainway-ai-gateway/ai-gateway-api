// Copyright(c) 2026 The Rainway AI Gateway (壬远AI网关) Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package api_key_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rainway-ai-gateway/ai-gateway-api/integration/testutil"
)

type sqlQueryDeltas struct {
	apiKeysPageSelect float64
	apiKeysCount      float64
	quotaPlanInSelect float64
	rateLimitInSelect float64
	routeRuleInSelect float64
	entityInSelect    float64
}

func TestAPIKeyListPerformanceCounts(t *testing.T) {
	oldGlobalURL := testutil.GetClient().BaseURL
	smPerf, err := testutil.StartServerWithMonitorAuto("")
	require.NoError(t, err)
	t.Cleanup(func() {
		smPerf.Shutdown()
		testutil.SetServerURL(oldGlobalURL)
	})

	client := &testutil.Client{
		BaseURL:    strings.TrimRight(smPerf.ServerURL, "/"),
		HTTPClient: &http.Client{Timeout: 15 * time.Second},
	}
	require.NotEmpty(t, smPerf.MonitorURL)
	require.NotNil(t, smPerf.Redis)

	createEntityTypeResp, err := client.Post("/open-api/v1/entity-types", map[string]interface{}{
		"type_name":   testutil.UniqueEntityTypeName(),
		"description": "perf count fixture type",
		"level":       1,
	})
	require.NoError(t, err)
	require.Equal(t, 200, createEntityTypeResp.ErrNum, createEntityTypeResp.ErrMsg)
	typeName := mustDataString(t, createEntityTypeResp, "type_name")

	createEntityResp, err := client.Post("/open-api/v1/entities", map[string]interface{}{
		"name": testutil.UniqueEntityName(),
		"type": typeName,
	})
	require.NoError(t, err)
	require.Equal(t, 200, createEntityResp.ErrNum, createEntityResp.ErrMsg)
	entID := mustDataString(t, createEntityResp, "id")

	// 25 个 key 全部带齐 4 类关联，且为非无限配额同单位 total_token，保证每类关联和 Redis MGET 都走到。
	for i := 0; i < 25; i++ {
		resp, err := client.Post("/open-api/v1/api-keys", map[string]interface{}{
			"description": testutil.UniqueAPIKeyDesc(),
			"entity_id":   entID,
			"quota_plan": map[string]interface{}{
				"unlimited": false, "quota": 10000, "unit": "total_token", "reset_period": "never",
			},
			"rate_limit_policy": map[string]interface{}{
				"enabled": true,
				"rules": map[string]interface{}{
					"tpm": []interface{}{
						map[string]interface{}{"name": "tpm_1", "model": "*", "window_minutes": 1, "max_tokens": 1000, "step_minutes": 1},
					},
					"rpm": []interface{}{},
				},
			},
			"route_rules": map[string]interface{}{
				"enabled": true,
				"rules": []interface{}{
					map[string]interface{}{
						"name": "r-perf", "cond": "default_t()",
						"targets": []interface{}{map[string]interface{}{"cluster_name": "cluster-perf", "weight": 100}},
					},
				},
			},
		})
		require.NoError(t, err)
		require.Equal(t, 200, resp.ErrNum, resp.ErrMsg)
	}

	runKRequests := func(pageSize string, k int) {
		for i := 0; i < k; i++ {
			resp, err := client.Get("/open-api/v1/api-keys", map[string]string{
				"entity_id": entID, "page": "1", "page_size": pageSize,
			})
			require.NoError(t, err)
			require.Equal(t, 200, resp.ErrNum, "list failed: %s", resp.ErrMsg)
			var data map[string]interface{}
			require.NoError(t, json.Unmarshal(resp.Data, &data))
			list := data["list"].([]interface{})
			expectedLen := 20
			if pageSize == "1" {
				expectedLen = 1
			}
			assert.Len(t, list, expectedLen)
		}
	}

	const k = 5

	// 预热，排除连接池初始化等一次性开销。
	runKRequests("20", 1)

	// AK-2-012：SQL 条数常数级（用 Prometheus sql_access 计数差值，不写死墙钟耗时）。
	var deltasByPageSize = map[string]sqlQueryDeltas{}
	for _, ps := range []string{"20", "1"} {
		before := scrapeSQLCounters(t, smPerf.MonitorURL)
		runKRequests(ps, k)
		after := scrapeSQLCounters(t, smPerf.MonitorURL)
		d := sqlQueryDeltas{
			apiKeysPageSelect: after.apiKeysPageSelect - before.apiKeysPageSelect,
			apiKeysCount:      after.apiKeysCount - before.apiKeysCount,
			quotaPlanInSelect: after.quotaPlanInSelect - before.quotaPlanInSelect,
			rateLimitInSelect: after.rateLimitInSelect - before.rateLimitInSelect,
			routeRuleInSelect: after.routeRuleInSelect - before.routeRuleInSelect,
			entityInSelect:    after.entityInSelect - before.entityInSelect,
		}
		deltasByPageSize[ps] = d

		t.Run("AK-2-012 SQL 查询条数常数级 page_size="+ps, func(t *testing.T) {
			assert.Equal(t, float64(k), d.apiKeysPageSelect, "per request must run exactly 1 paged api_keys SELECT (no unpaged reload)")
			assert.Equal(t, float64(k), d.apiKeysCount, "per request must run exactly 1 COUNT(*) query")
			assert.Equal(t, float64(k), d.quotaPlanInSelect, "per request must run exactly 1 quota_plans IN query")
			assert.Equal(t, float64(k), d.rateLimitInSelect, "per request must run exactly 1 rate_limit_policies IN query")
			assert.Equal(t, float64(k), d.routeRuleInSelect, "per request must run exactly 1 route_rules IN query")
			assert.Equal(t, float64(k), d.entityInSelect, "per request must run exactly 1 entities IN query")
		})
	}
	t.Run("AK-2-012 page_size=1 与 20 的 SQL 增量完全一致", func(t *testing.T) {
		assert.Equal(t, deltasByPageSize["1"], deltasByPageSize["20"])
	})

	// AK-2-013：Redis 命令数与页大小无关（每次请求仅 1 条 MGET，不再有逐 key GET）。
	runKRequests("1", 1)
	runKRequests("20", 1)

	redisBefore20 := smPerf.Redis.CommandCount()
	runKRequests("20", k)
	redisDelta20 := smPerf.Redis.CommandCount() - redisBefore20

	redisBefore1 := smPerf.Redis.CommandCount()
	runKRequests("1", k)
	redisDelta1 := smPerf.Redis.CommandCount() - redisBefore1

	t.Run("AK-2-013 Redis 批量 MGET 命令数不随页大小增长", func(t *testing.T) {
		assert.Equal(t, k, redisDelta20, "5 list requests at page_size=20 must issue ~1 MGET per request (got %d Redis commands)", redisDelta20)
		assert.Equal(t, k, redisDelta1, "5 list requests at page_size=1 must issue ~1 MGET per request (got %d Redis commands)", redisDelta1)
		assert.Equal(t, redisDelta1, redisDelta20)
	})
}

func mustDataString(t *testing.T, resp *testutil.APIResponse, field string) string {
	t.Helper()
	v, err := testutil.GetDataField(resp, field)
	require.NoError(t, err)
	s, ok := v.(string)
	require.True(t, ok)
	return s
}

func scrapeSQLCounters(t *testing.T, monitorURL string) sqlQueryDeltas {
	t.Helper()
	resp, err := http.Get(monitorURL + "/monitor/metrics")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	var out sqlQueryDeltas
	for _, line := range strings.Split(string(body), "\n") {
		if !strings.HasPrefix(line, "sql_access{") {
			continue
		}
		sqlStart := strings.Index(line, `sql="`)
		if sqlStart < 0 {
			continue
		}
		rest := line[sqlStart+5:]
		sqlEnd := strings.IndexByte(rest, '"')
		if sqlEnd < 0 {
			continue
		}
		labelSQL := strings.ToLower(rest[:sqlEnd])
		fields := strings.Fields(line)
		val, err := strconv.ParseFloat(fields[len(fields)-1], 64)
		if err != nil {
			continue
		}

		if strings.Contains(labelSQL, "from api_keys") {
			if strings.Contains(labelSQL, "count(*)") {
				out.apiKeysCount += val
			} else {
				out.apiKeysPageSelect += val
			}
		}
		if !strings.Contains(labelSQL, "in(") {
			continue
		}
		switch {
		case strings.Contains(labelSQL, "from quota_plans"):
			out.quotaPlanInSelect += val
		case strings.Contains(labelSQL, "from rate_limit_policies"):
			out.rateLimitInSelect += val
		case strings.Contains(labelSQL, "from route_rules"):
			out.routeRuleInSelect += val
		case strings.Contains(labelSQL, "from entities"):
			out.entityInSelect += val
		}
	}
	return out
}
