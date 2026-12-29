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
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rainway-ai-gateway/ai-gateway-api/integration/testutil"
)

func epClient() *testutil.Client {
	return &testutil.Client{
		BaseURL:    strings.TrimRight(sm.ServerURL, "/"),
		HTTPClient: &http.Client{Timeout: 20 * time.Second},
	}
}

func epListIDs(t *testing.T, list []interface{}) []string {
	t.Helper()
	out := make([]string, 0, len(list))
	for _, item := range list {
		m, ok := item.(map[string]interface{})
		require.True(t, ok)
		id, ok := m["id"].(string)
		require.True(t, ok)
		out = append(out, id)
	}
	return out
}

func epListOK(t *testing.T, cli *testutil.Client, params map[string]string) ([]interface{}, map[string]interface{}) {
	t.Helper()
	resp, err := cli.Get("/open-api/v1/entities", params)
	require.NoError(t, err)
	require.Equal(t, 200, resp.ErrNum, "list failed: %s", resp.ErrMsg)
	list, err := testutil.GetDataListField(resp, "list")
	require.NoError(t, err)
	require.NotNil(t, list)
	pagRaw, err := testutil.GetDataField(resp, "pagination")
	require.NoError(t, err)
	pag, ok := pagRaw.(map[string]interface{})
	require.True(t, ok)
	return list, pag
}

func epCreateTypeOK(t *testing.T, typeName string, level int) string {
	t.Helper()
	if _, err := testutil.CreateEntityType(typeName, level); err != nil {
		t.Fatalf("create entity type %s failed: %v", typeName, err)
	}
	return typeName
}

func epCreateEntOK(t *testing.T, name, typeName, parentID string) string {
	t.Helper()
	id, err := testutil.CreateEntity(name, typeName, parentID)
	if err != nil {
		t.Fatalf("create entity %s failed: %v", name, err)
	}
	return id
}

func TestEntityListCountAndBatch(t *testing.T) {
	cli := epClient()

	t.Run("E-2-009 显式分页 total 跨页一致与组合过滤", func(t *testing.T) {
		tMain := epCreateTypeOK(t, testutil.UniqueEntityTypeName(), 1)
		tP := epCreateTypeOK(t, testutil.UniqueEntityTypeName(), 1)
		tC := epCreateTypeOK(t, testutil.UniqueEntityTypeName(), 2)

		allMainIDs := make([]string, 0, 23)
		names := make([]string, 0, 23)
		var childIDs []string
		var p1, p2 string
		t.Cleanup(func() {
			for _, id := range childIDs {
				_ = testutil.DeleteEntity(id)
			}
			for _, id := range allMainIDs {
				_ = testutil.DeleteEntity(id)
			}
			if p1 != "" {
				_ = testutil.DeleteEntity(p1)
			}
			if p2 != "" {
				_ = testutil.DeleteEntity(p2)
			}
			_ = testutil.DeleteEntityType(tC)
			_ = testutil.DeleteEntityType(tP)
			_ = testutil.DeleteEntityType(tMain)
		})

		for i := 0; i < 23; i++ {
			name := testutil.UniqueEntityName()
			names = append(names, name)
			allMainIDs = append(allMainIDs, epCreateEntOK(t, name, tMain, ""))
		}
		p1 = epCreateEntOK(t, testutil.UniqueEntityName(), tP, "")
		p2 = epCreateEntOK(t, testutil.UniqueEntityName(), tP, "")
		expectedP1Children := make([]string, 0, 3)
		for i := 0; i < 3; i++ {
			id := epCreateEntOK(t, testutil.UniqueEntityName(), tC, p1)
			childIDs = append(childIDs, id)
			expectedP1Children = append(expectedP1Children, id)
		}
		p2Child := epCreateEntOK(t, testutil.UniqueEntityName(), tC, p2)
		childIDs = append(childIDs, p2Child)

		// Paginated across 3 pages with fixed total=23 and ElementsMatch union.
		gotIDs := []string{}
		for _, ps := range []string{"1", "2", "3"} {
			list, pag := epListOK(t, cli, map[string]string{"type": tMain, "page_size": "10", "page": ps})
			assert.Equal(t, float64(23), pag["total"], "page %s total must be 23", ps)
			gotIDs = append(gotIDs, epListIDs(t, list)...)
		}
		assert.ElementsMatch(t, allMainIDs, gotIDs)
		assert.Len(t, gotIDs, 23, "no duplicate IDs across pages")

		// id exact filter with explicit pagination.
		list, pag := epListOK(t, cli, map[string]string{"type": tMain, "id": allMainIDs[7], "page_size": "20"})
		assert.Equal(t, float64(1), pag["total"])
		assert.Equal(t, []string{allMainIDs[7]}, epListIDs(t, list))

		// name exact match: full name -> 1, full name + suffix "zz" -> 0, stripped prefix -> set equal to strings.Contains matches.
		list, pag = epListOK(t, cli, map[string]string{"type": tMain, "name": names[3]})
		assert.Equal(t, float64(1), pag["total"])
		assert.Equal(t, []string{allMainIDs[3]}, epListIDs(t, list))

		list, pag = epListOK(t, cli, map[string]string{"type": tMain, "name": names[3] + "zz"})
		assert.Equal(t, float64(0), pag["total"], "name is exact match, full name + zz must return 0")
		assert.Empty(t, list)

		// Stripped substring prefix is NOT a full name -> exact name match must return 0
		// (compute exact matches defensively in case of any name collision).
		prefix := names[3][:len(names[3])-2]
		expectedExactPrefixIDs := []string{}
		for i, n := range names {
			if n == prefix {
				expectedExactPrefixIDs = append(expectedExactPrefixIDs, allMainIDs[i])
			}
		}
		list, pag = epListOK(t, cli, map[string]string{"type": tMain, "name": prefix})
		assert.Equal(t, float64(len(expectedExactPrefixIDs)), pag["total"])
		assert.ElementsMatch(t, expectedExactPrefixIDs, epListIDs(t, list))

		// parent_id combination filter across 2 pages.
		p1IDs := []string{}
		for _, pg := range []string{"1", "2"} {
			list, pag = epListOK(t, cli, map[string]string{"type": tC, "parent_id": p1, "page_size": "2", "page": pg})
			assert.Equal(t, float64(3), pag["total"])
			p1IDs = append(p1IDs, epListIDs(t, list)...)
		}
		assert.ElementsMatch(t, expectedP1Children, p1IDs)

		// Unpaginated filter on P2 returns only its child with total=len.
		list, pag = epListOK(t, cli, map[string]string{"type": tC, "parent_id": p2})
		assert.Equal(t, float64(1), pag["total"])
		assert.Equal(t, []string{p2Child}, epListIDs(t, list))
	})

	t.Run("E-2-010 列表批量预加载字段与 balance 与详情一致", func(t *testing.T) {
		tFull := epCreateTypeOK(t, testutil.UniqueEntityTypeName(), 1)
		// Create A (full associated configs) and B (minimal defaults).
		respA, err := cli.Post("/open-api/v1/entities", map[string]interface{}{
			"name":        testutil.UniqueEntityName(),
			"type":        tFull,
			"description": "full entity A",
			"quota_plan": map[string]interface{}{
				"unlimited": false, "quota": 50000, "unit": "total_token", "reset_period": "monthly", "pass_when_no_enough_quota": true,
			},
			"rate_limit_policy": map[string]interface{}{
				"enabled": true,
				"rules": map[string]interface{}{
					"tpm": []interface{}{map[string]interface{}{"name": "tpm_e1", "model": "*", "window_minutes": 1, "max_tokens": 5000, "step_minutes": 1}},
					"rpm": []interface{}{},
				},
			},
			"route_rules": map[string]interface{}{
				"enabled": true,
				"rules": []interface{}{
					map[string]interface{}{"name": "er-a", "cond": "default_t()", "targets": []interface{}{map[string]interface{}{"cluster_name": "c-ent-a", "weight": 100}}},
				},
			},
		})
		require.NoError(t, err)
		require.Equal(t, 200, respA.ErrNum, respA.ErrMsg)
		idA, err := testutil.GetDataField(respA, "id")
		require.NoError(t, err)
		idAStr := idA.(string)
		t.Cleanup(func() { _ = testutil.DeleteEntity(idAStr) })

		respB, err := cli.Post("/open-api/v1/entities", map[string]interface{}{
			"name": testutil.UniqueEntityName(), "type": tFull, "description": "minimal entity B",
		})
		require.NoError(t, err)
		require.Equal(t, 200, respB.ErrNum, respB.ErrMsg)
		idB, err := testutil.GetDataField(respB, "id")
		require.NoError(t, err)
		idBStr := idB.(string)
		t.Cleanup(func() { _ = testutil.DeleteEntity(idBStr) })
		t.Cleanup(func() { _ = testutil.DeleteEntityType(tFull) })

		list, total, errList := epListRaw(t, cli, map[string]string{"type": tFull, "page": "1", "page_size": "20"})
		require.NoError(t, errList)
		assert.Equal(t, 2, total)
		require.Len(t, list, 2)

		for _, itemRaw := range list {
			item := itemRaw.(map[string]interface{})
			id := item["id"].(string)
			detResp, err := cli.Get("/open-api/v1/entities/" + id)
			require.NoError(t, err)
			require.Equal(t, 200, detResp.ErrNum)
			var det map[string]interface{}
			require.NoError(t, jsonUnmarshalData(detResp, &det))

			assert.Equal(t, det["quota_plan"], item["quota_plan"], "quota_plan must equal detail")
			assert.Equal(t, det["rate_limit_policy"], item["rate_limit_policy"], "rate_limit_policy must equal detail")
			assert.Equal(t, det["route_rules"], item["route_rules"], "route_rules must equal detail")
			qp := item["quota_plan"].(map[string]interface{})
			bal, ok := qp["balance"].(map[string]interface{})
			require.True(t, ok, "balance must be an object")
			assert.Contains(t, bal, "used")
			assert.Contains(t, bal, "remaining")

			// Internal FK fields must not leak.
			for _, k := range []string{"quota_plan_id", "rate_limit_policy_id", "route_rules_id", "inner_id"} {
				_, exists := item[k]
				assert.False(t, exists, "internal field %s must not be exposed", k)
			}
			if id == idAStr {
				assert.True(t, item["route_rules"].(map[string]interface{})["enabled"].(bool))
				assert.Equal(t, float64(50000), qp["quota"])
			}
		}
	})

	t.Run("E-2-011 无参全量与空串/混合分页参数边界", func(t *testing.T) {
		tPg := epCreateTypeOK(t, testutil.UniqueEntityTypeName(), 1)
		ids := make([]string, 0, 25)
		t.Cleanup(func() {
			for _, id := range ids {
				_ = testutil.DeleteEntity(id)
			}
			_ = testutil.DeleteEntityType(tPg)
		})
		for i := 0; i < 25; i++ {
			ids = append(ids, epCreateEntOK(t, testutil.UniqueEntityName(), tPg, ""))
		}

		// 1. No pagination params -> full 25.
		list, pag := epListOK(t, cli, map[string]string{"type": tPg})
		assert.Equal(t, float64(25), pag["total"])
		assert.Equal(t, float64(25), pag["page_size"])
		assert.Len(t, list, 25)
		assert.ElementsMatch(t, ids, epListIDs(t, list))

		// 2. page=&page_size= both empty strings -> unpaginated full 25.
		list, pag = epListOK(t, cli, map[string]string{"type": tPg, "page": "", "page_size": ""})
		assert.Equal(t, float64(25), pag["total"])
		assert.Equal(t, float64(25), pag["page_size"])
		assert.Len(t, list, 25)

		// 3. page=2 non-empty, page_size="" -> explicit pagination default 20 -> page 2 has 5 items, total 25.
		list, pag = epListOK(t, cli, map[string]string{"type": tPg, "page": "2", "page_size": ""})
		assert.Equal(t, float64(2), pag["page"])
		assert.Equal(t, float64(20), pag["page_size"])
		assert.Equal(t, float64(25), pag["total"])
		assert.Len(t, list, 5)
		page2IDs := epListIDs(t, list)
		notOnP2 := []string{}
		for _, id := range ids {
			found := false
			for _, pid := range page2IDs {
				if pid == id {
					found = true
					break
				}
			}
			if !found {
				notOnP2 = append(notOnP2, id)
			}
		}
		assert.Len(t, notOnP2, 20)

		// 4. Only page_size=5 -> explicit pagination page=1 size=5 total=25.
		list, pag = epListOK(t, cli, map[string]string{"type": tPg, "page_size": "5"})
		assert.Equal(t, float64(1), pag["page"])
		assert.Equal(t, float64(5), pag["page_size"])
		assert.Equal(t, float64(25), pag["total"])
		assert.Len(t, list, 5)
	})
}
