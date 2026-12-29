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

package entity_test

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

func epListRaw(t *testing.T, cli *testutil.Client, params map[string]string) ([]interface{}, int, error) {
	t.Helper()
	resp, err := cli.Get("/open-api/v1/entities", params)
	if err != nil {
		return nil, 0, err
	}
	if resp.ErrNum != 200 {
		return nil, 0, &epErr{msg: resp.ErrMsg}
	}
	var data map[string]interface{}
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		return nil, 0, err
	}
	rawList := data["list"].([]interface{})
	pag := data["pagination"].(map[string]interface{})
	return rawList, int(pag["total"].(float64)), nil
}

func jsonUnmarshalData(resp *testutil.APIResponse, target interface{}) error {
	return json.Unmarshal(resp.Data, target)
}

type epErr struct{ msg string }

func (e *epErr) Error() string { return "entity list error: " + e.msg }

func TestEntityListSQLPerfCounts(t *testing.T) {
	t.Run("E-2-012 列表查询 SQL 常数级与无二次全量拉取", func(t *testing.T) {
		oldGlobalURL := testutil.GetClient().BaseURL
		smPerf, err := testutil.StartServerWithMonitorAuto("")
		require.NoError(t, err)
		t.Cleanup(func() {
			smPerf.Shutdown()
			testutil.SetServerURL(oldGlobalURL)
		})
		require.NotEmpty(t, smPerf.MonitorURL)

		cli := &testutil.Client{
			BaseURL:    strings.TrimRight(smPerf.ServerURL, "/"),
			HTTPClient: &http.Client{Timeout: 20 * time.Second},
		}

		typeName := testutil.UniqueEntityTypeName()
		r1, err := cli.Post("/open-api/v1/entity-types", map[string]interface{}{
			"type_name": typeName, "description": "perf fixture type", "level": 1,
		})
		require.NoError(t, err)
		require.Equal(t, 200, r1.ErrNum, r1.ErrMsg)

		// 25 entities all with all 3 non-null foreign keys so every page triggers all 3 IN queries.
		for i := 0; i < 25; i++ {
			resp, err := cli.Post("/open-api/v1/entities", map[string]interface{}{
				"name": testutil.UniqueEntityName(),
				"type": typeName,
				"quota_plan": map[string]interface{}{
					"unlimited": false, "quota": 10000, "unit": "total_token", "reset_period": "never",
				},
				"rate_limit_policy": map[string]interface{}{
					"enabled": true,
					"rules": map[string]interface{}{
						"tpm": []interface{}{map[string]interface{}{"name": "tpm_e", "model": "*", "window_minutes": 1, "max_tokens": 1000, "step_minutes": 1}},
						"rpm": []interface{}{},
					},
				},
				"route_rules": map[string]interface{}{
					"enabled": true,
					"rules": []interface{}{
						map[string]interface{}{"name": "r-e", "cond": "default_t()", "targets": []interface{}{map[string]interface{}{"cluster_name": "cluster-e", "weight": 100}}},
					},
				},
			})
			require.NoError(t, err)
			require.Equal(t, 200, resp.ErrNum, "perf fixture entity %d create failed: %s", i, resp.ErrMsg)
		}

		runN := func(params map[string]string, n int) {
			for i := 0; i < n; i++ {
				resp, err := cli.Get("/open-api/v1/entities", params)
				require.NoError(t, err)
				require.Equal(t, 200, resp.ErrNum, resp.ErrMsg)
			}
		}

		// Warmup.
		runN(map[string]string{"type": typeName, "page": "1", "page_size": "20"}, 1)

		const k = 5
		var d20, d1 entitySQLCounters
		for _, tc := range []struct {
			ps string
			d  *entitySQLCounters
		}{{"20", &d20}, {"1", &d1}} {
			params := map[string]string{"type": typeName, "page": "1", "page_size": tc.ps}
			before := scrapeEntitySQLCounters(t, smPerf.MonitorURL)
			runN(params, k)
			after := scrapeEntitySQLCounters(t, smPerf.MonitorURL)
			tc.d.entPageSelect = after.entPageSelect - before.entPageSelect
			tc.d.entCount = after.entCount - before.entCount
			tc.d.quotaIn = after.quotaIn - before.quotaIn
			tc.d.rateIn = after.rateIn - before.rateIn
			tc.d.routeIn = after.routeIn - before.routeIn
			tc.d.quotaSingle = after.quotaSingle - before.quotaSingle
			tc.d.rateSingle = after.rateSingle - before.rateSingle
			tc.d.routeSingle = after.routeSingle - before.routeSingle
		}

		assert.Equal(t, float64(k), d20.entPageSelect, "explicit page must issue exactly 1 api_keys/entities page SELECT per request (no unpaged reload)")
		assert.Equal(t, float64(k), d20.entCount, "explicit page must issue exactly 1 COUNT(*) per request")
		assert.Equal(t, float64(k), d20.quotaIn, "quota_plans batch IN per request")
		assert.Equal(t, float64(k), d20.rateIn, "rate_limit_policies batch IN per request")
		assert.Equal(t, float64(k), d20.routeIn, "route_rules batch IN per request")
		assert.Zero(t, d20.quotaSingle, "no per-row FetchQuotaPlan single SELECT")
		assert.Zero(t, d20.rateSingle, "no per-row FetchRateLimitPolicy single SELECT")
		assert.Zero(t, d20.routeSingle, "no per-row FetchRouteRulesByID single SELECT")

		assert.Equal(t, d20, d1, "SQL deltas must be identical for page_size=20 and page_size=1")

		// Unpaginated full mode: 5 requests must issue 5 SELECT and 0 COUNT(*), batch IN still 5 each, zero single queries.
		before := scrapeEntitySQLCounters(t, smPerf.MonitorURL)
		runN(map[string]string{"type": typeName}, k)
		after := scrapeEntitySQLCounters(t, smPerf.MonitorURL)
		assert.Equal(t, float64(k), after.entPageSelect-before.entPageSelect)
		assert.Zero(t, after.entCount-before.entCount, "unpaginated mode must not run extra COUNT(*) queries")
		assert.Equal(t, float64(k), after.quotaIn-before.quotaIn)
		assert.Equal(t, float64(k), after.rateIn-before.rateIn)
		assert.Equal(t, float64(k), after.routeIn-before.routeIn)
		assert.Zero(t, after.quotaSingle-before.quotaSingle)
		assert.Zero(t, after.rateSingle-before.rateSingle)
		assert.Zero(t, after.routeSingle-before.routeSingle)
	})
}

type entitySQLCounters struct {
	entPageSelect float64
	entCount      float64
	quotaIn       float64
	rateIn        float64
	routeIn       float64
	quotaSingle   float64
	rateSingle    float64
	routeSingle   float64
}

func scrapeEntitySQLCounters(t *testing.T, monitorURL string) entitySQLCounters {
	t.Helper()
	resp, err := http.Get(monitorURL + "/monitor/metrics")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	var out entitySQLCounters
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

		if strings.Contains(labelSQL, "from entities") {
			if strings.Contains(labelSQL, "count(*)") {
				out.entCount += val
			} else {
				out.entPageSelect += val
			}
		}
		hasIn := strings.Contains(labelSQL, "in(")
		isSingleByID := strings.Contains(labelSQL, "(id=?)")
		switch {
		case strings.Contains(labelSQL, "from quota_plans"):
			if hasIn {
				out.quotaIn += val
			} else if isSingleByID {
				out.quotaSingle += val
			}
		case strings.Contains(labelSQL, "from rate_limit_policies"):
			if hasIn {
				out.rateIn += val
			} else if isSingleByID {
				out.rateSingle += val
			}
		case strings.Contains(labelSQL, "from route_rules"):
			if hasIn {
				out.routeIn += val
			} else if isSingleByID {
				out.routeSingle += val
			}
		}
	}
	return out
}
