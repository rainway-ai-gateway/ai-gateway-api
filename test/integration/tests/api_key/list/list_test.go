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

package api_key_test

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

func TestAPIKey_List(t *testing.T) {
	id1, err := testutil.CreateAPIKey("enabled-true-key", "")
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}
	_, err = testutil.GetClient().Patch("/open-api/v1/api-keys/"+id1, map[string]interface{}{
		"quota_plan": map[string]interface{}{"unlimited": false, "quota": 1000000, "unit": "total_token", "reset_period": "monthly"},
	})
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}
	id2, err := testutil.CreateAPIKey("enabled-false-key", "")
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}
	_, err = testutil.GetClient().Patch("/open-api/v1/api-keys/"+id2, map[string]interface{}{"enabled": false})
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	t.Run("AK-2-001 列表返回包含 balance", func(t *testing.T) {
		resp, err := testutil.GetClient().Get("/open-api/v1/api-keys", map[string]string{"page": "1", "page_size": "20"})
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		testutil.AssertSuccess(t, resp)
		var data map[string]interface{}
		json.Unmarshal(resp.Data, &data)
		list := data["list"].([]interface{})
		assert.GreaterOrEqual(t, len(list), 2)
		found := false
		for _, item := range list {
			apiKey := item.(map[string]interface{})
			qp := apiKey["quota_plan"].(map[string]interface{})
			if unlimited, ok := qp["unlimited"].(bool); ok && !unlimited {
				assert.Contains(t, qp, "balance")
				found = true
			}
		}
		if !found {
			t.Skip("no non-unlimited api-key found with balance")
		}
	})

	t.Run("AK-2-002 列表分页参数", func(t *testing.T) {
		resp, err := testutil.GetClient().Get("/open-api/v1/api-keys", map[string]string{"page": "1", "page_size": "1"})
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		testutil.AssertSuccess(t, resp)
		testutil.AssertListFieldLen(t, resp, "list", 1)
		testutil.AssertPagination(t, resp, 1, 1, 2)
	})

	t.Run("AK-2-003 按 enabled 过滤", func(t *testing.T) {
		resp, err := testutil.GetClient().Get("/open-api/v1/api-keys", map[string]string{"enabled": "false"})
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		testutil.AssertSuccess(t, resp)
		var data map[string]interface{}
		json.Unmarshal(resp.Data, &data)
		for _, item := range data["list"].([]interface{}) {
			assert.Equal(t, false, item.(map[string]interface{})["enabled"])
		}
	})

	t.Run("AK-2-004 无分页参数时的默认分页", func(t *testing.T) {
		resp, err := testutil.GetClient().Get("/open-api/v1/api-keys")
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		testutil.AssertSuccess(t, resp)
		testutil.AssertPagination(t, resp, 1, 20, 2)

		list, err := testutil.GetDataListField(resp, "list")
		if err != nil {
			t.Fatalf("parse list: %v", err)
		}
		assert.LessOrEqual(t, len(list), 20, "default page_size must truncate the list")
	})

	t.Run("AK-2-005 相邻页不重复", func(t *testing.T) {
		ids := make([]string, 0, 2)
		for _, page := range []string{"1", "2"} {
			resp, err := testutil.GetClient().Get("/open-api/v1/api-keys", map[string]string{"page": page, "page_size": "1"})
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			testutil.AssertSuccess(t, resp)
			testutil.AssertListFieldLen(t, resp, "list", 1)

			list, err := testutil.GetDataListField(resp, "list")
			if err != nil {
				t.Fatalf("parse list: %v", err)
			}
			id, _ := list[0].(map[string]interface{})["id"].(string)
			ids = append(ids, id)
		}
		assert.NotEqual(t, ids[0], ids[1], "adjacent pages must not repeat the same object")
	})

	t.Run("AK-2-006 非法分页值仍返回 422", func(t *testing.T) {
		for _, tc := range []struct {
			query   map[string]string
			wantMsg string
		}{
			{map[string]string{"page": "0"}, "page must be > 0"},
			{map[string]string{"page": "-1"}, "page must be > 0"},
			{map[string]string{"page_size": "0"}, "page_size must be between 1 and 100"},
			{map[string]string{"page_size": "101"}, "page_size must be between 1 and 100"},
		} {
			resp, err := testutil.GetClient().Get("/open-api/v1/api-keys", tc.query)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			assert.Equal(t, 422, resp.ErrNum, "query=%v", tc.query)
			assert.Contains(t, resp.ErrMsg, tc.wantMsg, "query=%v", tc.query)
		}
	})

	t.Run("AK-2-007 过滤条件下 total 与 list 一致", func(t *testing.T) {
		for _, tc := range []struct {
			enabled string
			want    int
		}{
			{"false", 1},
			{"true", 1},
		} {
			resp, err := testutil.GetClient().Get("/open-api/v1/api-keys", map[string]string{"enabled": tc.enabled})
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			testutil.AssertSuccess(t, resp)
			// 默认分页仍生效（page=1/page_size=20），total 仅统计过滤后的记录（issue #303）。
			testutil.AssertPagination(t, resp, 1, 20, tc.want)

			list, err := testutil.GetDataListField(resp, "list")
			if err != nil {
				t.Fatalf("parse list: %v", err)
			}
			assert.Len(t, list, tc.want, "enabled=%s", tc.enabled)
		}
	})

	t.Run("AK-2-337 列表批量预加载与 COUNT(*) 回归", runAPIKeyListBatchRegression)

	t.Cleanup(func() {
		testutil.DeleteAPIKey(id1)
		testutil.DeleteAPIKey(id2)
	})
}

func runAPIKeyListBatchRegression(t *testing.T) {
	entTypeID := testutil.UniqueEntityTypeName()
	_, err := testutil.CreateEntityType(entTypeID, 1)
	require.NoError(t, err)

	var (
		entListID, entFullID, entBalID string
		entFullName                    = testutil.UniqueEntityName()
		createdKeyIDs                  []string
		listKeyIDs                     []string
	)
	for _, item := range []struct {
		slot string
		name string
	}{
		{"list", testutil.UniqueEntityName()},
		{"full", entFullName},
		{"bal", testutil.UniqueEntityName()},
	} {
		id, err := testutil.CreateEntity(item.name, entTypeID, "")
		require.NoError(t, err)
		switch item.slot {
		case "list":
			entListID = id
		case "full":
			entFullID = id
		case "bal":
			entBalID = id
		}
	}

	t.Cleanup(func() {
		for _, id := range createdKeyIDs {
			_ = testutil.DeleteAPIKey(id)
		}
		_ = testutil.DeleteEntity(entListID)
		_ = testutil.DeleteEntity(entFullID)
		_ = testutil.DeleteEntity(entBalID)
		_ = testutil.DeleteEntityType(entTypeID)
	})

	createKey := func(body map[string]interface{}, entityID string) string {
		if body == nil {
			body = map[string]interface{}{}
		}
		body["entity_id"] = entityID
		if _, ok := body["description"]; !ok {
			body["description"] = testutil.UniqueAPIKeyDesc()
		}
		resp, err := testutil.GetClient().Post("/open-api/v1/api-keys", body)
		require.NoError(t, err)
		require.Equal(t, 200, resp.ErrNum, "create key failed: %s", resp.ErrMsg)
		idVal, err := testutil.GetDataField(resp, "id")
		require.NoError(t, err)
		id := idVal.(string)
		createdKeyIDs = append(createdKeyIDs, id)
		return id
	}

	getDetail := func(id string) map[string]interface{} {
		resp, err := testutil.GetClient().Get("/open-api/v1/api-keys/"+id, nil)
		require.NoError(t, err)
		require.Equal(t, 200, resp.ErrNum, "get detail failed: %s", resp.ErrMsg)
		var data map[string]interface{}
		require.NoError(t, json.Unmarshal(resp.Data, &data))
		return data
	}

	fetchPage := func(query map[string]string) ([]map[string]interface{}, int, int, int) {
		resp, err := testutil.GetClient().Get("/open-api/v1/api-keys", query)
		require.NoError(t, err)
		require.Equal(t, 200, resp.ErrNum, "list failed: %s", resp.ErrMsg)
		var data map[string]interface{}
		require.NoError(t, json.Unmarshal(resp.Data, &data))
		pag, ok := data["pagination"].(map[string]interface{})
		require.True(t, ok)
		page := int(pag["page"].(float64))
		pageSize := int(pag["page_size"].(float64))
		total := int(pag["total"].(float64))
		rawList, ok := data["list"].([]interface{})
		require.True(t, ok)
		items := make([]map[string]interface{}, 0, len(rawList))
		for _, v := range rawList {
			items = append(items, v.(map[string]interface{}))
		}
		return items, page, pageSize, total
	}

	itemIDs := func(items []map[string]interface{}) []string {
		ids := make([]string, 0, len(items))
		for _, it := range items {
			ids = append(ids, it["id"].(string))
		}
		return ids
	}

	t.Run("AK-2-008 组合过滤与多页 total 一致性", func(t *testing.T) {
		var allIDs, enabledTrueIDs, enabledTrueUnlimitedIDs, enabledFalseIDs []string
		for i := 0; i < 25; i++ {
			enabled := i%2 == 0
			unlimitedQuota := i%5 == 0
			id := createKey(map[string]interface{}{
				"enabled":         enabled,
				"unlimited_quota": unlimitedQuota,
			}, entListID)
			allIDs = append(allIDs, id)
			listKeyIDs = append(listKeyIDs, id)
			if enabled {
				enabledTrueIDs = append(enabledTrueIDs, id)
				if unlimitedQuota {
					enabledTrueUnlimitedIDs = append(enabledTrueUnlimitedIDs, id)
				}
			} else {
				enabledFalseIDs = append(enabledFalseIDs, id)
			}
		}
		require.Len(t, enabledTrueIDs, 13)
		require.Len(t, enabledFalseIDs, 12)
		require.Len(t, enabledTrueUnlimitedIDs, 3)

		pagesIDs := make([][]string, 0, 3)
		for _, tc := range []struct {
			page    string
			wantPg  int
			wantLen int
		}{{"1", 1, 10}, {"2", 2, 10}, {"3", 3, 5}} {
			items, gotPage, gotPageSize, total := fetchPage(map[string]string{
				"entity_id": entListID, "page_size": "10", "page": tc.page,
			})
			assert.Equal(t, 25, total)
			assert.Equal(t, tc.wantPg, gotPage)
			assert.Equal(t, 10, gotPageSize)
			assert.Len(t, items, tc.wantLen)
			pagesIDs = append(pagesIDs, itemIDs(items))
		}
		combined := append(append(append([]string{}, pagesIDs[0]...), pagesIDs[1]...), pagesIDs[2]...)
		assert.ElementsMatch(t, allIDs, combined)

		items, _, _, total := fetchPage(map[string]string{
			"entity_id": entListID, "enabled": "true", "page_size": "20",
		})
		assert.Equal(t, 13, total)
		for _, it := range items {
			assert.Equal(t, true, it["enabled"])
		}
		assert.ElementsMatch(t, enabledTrueIDs, itemIDs(items))

		items, _, _, total = fetchPage(map[string]string{
			"entity_id": entListID, "enabled": "true", "unlimited_quota": "true", "page_size": "20",
		})
		assert.Equal(t, 3, total)
		assert.Len(t, items, 3)
		for _, it := range items {
			assert.Equal(t, true, it["enabled"])
			assert.Equal(t, true, it["unlimited_quota"])
		}
		assert.ElementsMatch(t, enabledTrueUnlimitedIDs, itemIDs(items))

		var disabledAll []string
		for _, page := range []string{"1", "2"} {
			items, _, _, total = fetchPage(map[string]string{
				"entity_id": entListID, "enabled": "false", "page_size": "10", "page": page,
			})
			assert.Equal(t, 12, total)
			disabledAll = append(disabledAll, itemIDs(items)...)
		}
		assert.ElementsMatch(t, enabledFalseIDs, disabledAll)
	})

	t.Run("AK-2-009 批量预加载嵌套字段与详情一致且不含 remaining_quota", func(t *testing.T) {
		idA := createKey(map[string]interface{}{
			"quota_plan": map[string]interface{}{
				"unlimited": false, "quota": 1234.5678, "unit": "RMB",
				"reset_period": "monthly", "pass_when_no_enough_quota": true,
			},
			"rate_limit_policy": map[string]interface{}{
				"enabled": true,
				"rules": map[string]interface{}{
					"tpm": []interface{}{
						map[string]interface{}{"name": "tpm_1", "model": "*", "window_minutes": 1, "max_tokens": 10000, "step_minutes": 1},
					},
					"rpm": []interface{}{
						map[string]interface{}{"name": "rpm_1", "model": "*", "window_minutes": 1, "max_requests": 100},
					},
					"max_concurrency": 5,
					"batch_limits":    map[string]interface{}{"max_create_rpm": 30, "max_active_batches": 4},
				},
			},
			"route_rules": map[string]interface{}{
				"enabled": true,
				"rules": []interface{}{
					map[string]interface{}{
						"name": "r-a", "cond": "default_t()",
						"targets": []interface{}{map[string]interface{}{"cluster_name": "cluster-a-337", "model": "", "weight": 100}},
					},
				},
			},
		}, entFullID)

		idB := createKey(map[string]interface{}{
			"quota_plan": map[string]interface{}{
				"unlimited": false, "quota": 500, "unit": "total_token", "reset_period": "never",
			},
			"route_rules": map[string]interface{}{
				"enabled": true,
				"rules": []interface{}{
					map[string]interface{}{
						"name": "r-b", "cond": "default_t()",
						"targets": []interface{}{map[string]interface{}{"cluster_name": "cluster-b-337", "weight": 100}},
					},
				},
			},
		}, entFullID)

		idC := createKey(nil, entFullID)

		items, _, _, total := fetchPage(map[string]string{
			"entity_id": entFullID, "page_size": "20",
		})
		assert.Equal(t, 3, total)
		require.Len(t, items, 3)
		byID := make(map[string]map[string]interface{}, len(items))
		for _, it := range items {
			byID[it["id"].(string)] = it
		}

		for _, id := range []string{idA, idB, idC} {
			it, ok := byID[id]
			require.True(t, ok, "key %s must appear in list", id)
			detail := getDetail(id)
			for _, field := range []string{"quota_plan", "rate_limit_policy", "route_rules", "entity"} {
				assert.Equal(t, detail[field], it[field], "id=%s field=%s", id, field)
			}
			_, hasRemainList := it["remaining_quota"]
			assert.False(t, hasRemainList, "list item must not contain remaining_quota")
			_, hasRemainDetail := detail["remaining_quota"]
			assert.False(t, hasRemainDetail, "detail must not contain remaining_quota")
		}

		qpA := byID[idA]["quota_plan"].(map[string]interface{})
		assert.InDelta(t, 1234.5678, qpA["quota"].(float64), 1e-9)
		rrB := byID[idB]["route_rules"].(map[string]interface{})
		rulesB := rrB["rules"].([]interface{})
		require.NotEmpty(t, rulesB)
		assert.Equal(t, "r-b", rulesB[0].(map[string]interface{})["name"])
		rrC := byID[idC]["route_rules"].(map[string]interface{})
		assert.Equal(t, false, rrC["enabled"])
		assert.Empty(t, rrC["rules"].([]interface{}))
		entC := byID[idC]["entity"].(map[string]interface{})
		assert.Equal(t, entFullName, entC["name"])
	})

	t.Run("AK-2-010 批量实时余额读取与欠费口径", func(t *testing.T) {
		idA := createKey(map[string]interface{}{
			"quota_plan": map[string]interface{}{"unlimited": false, "quota": 1000, "unit": "total_token", "reset_period": "never"},
		}, entBalID)
		idB := createKey(map[string]interface{}{
			"quota_plan": map[string]interface{}{"unlimited": false, "quota": 1000, "unit": "total_token", "reset_period": "never"},
		}, entBalID)

		keyValA := getDetail(idA)["key"].(string)
		keyValB := getDetail(idB)["key"].(string)
		require.NotEmpty(t, keyValA)
		require.NotEmpty(t, keyValB)

		sm.SetQuotaRemaining(keyValA, 600, "total_token")
		sm.SetQuotaRemaining(keyValB, -50, "total_token")

		items, _, _, total := fetchPage(map[string]string{"entity_id": entBalID, "page_size": "20"})
		assert.Equal(t, 2, total)
		byID := make(map[string]map[string]interface{}, len(items))
		for _, it := range items {
			byID[it["id"].(string)] = it
		}

		balA := byID[idA]["quota_plan"].(map[string]interface{})["balance"].(map[string]interface{})
		assert.InDelta(t, 400, balA["used"].(float64), 1e-6)
		assert.InDelta(t, 600, balA["remaining"].(float64), 1e-6)

		balB := byID[idB]["quota_plan"].(map[string]interface{})["balance"].(map[string]interface{})
		assert.InDelta(t, 1050, balB["used"].(float64), 1e-6)
		assert.InDelta(t, 0, balB["remaining"].(float64), 1e-6)

		assert.Equal(t, getDetail(idA)["quota_plan"].(map[string]interface{})["balance"], balA)
		assert.Equal(t, getDetail(idB)["quota_plan"].(map[string]interface{})["balance"], balB)
	})

	t.Run("AK-2-011 超 20 条时无分页参数仍默认 20 条且跨页不重复", func(t *testing.T) {
		require.Len(t, listKeyIDs, 25)

		items1, page1, ps1, total1 := fetchPage(map[string]string{"entity_id": entListID})
		assert.Equal(t, 1, page1)
		assert.Equal(t, 20, ps1)
		assert.Equal(t, 25, total1)
		assert.Len(t, items1, 20)

		items2, page2, ps2, total2 := fetchPage(map[string]string{"entity_id": entListID, "page": "2"})
		assert.Equal(t, 2, page2)
		assert.Equal(t, 20, ps2)
		assert.Equal(t, 25, total2)
		assert.Len(t, items2, 5)

		combined := append(itemIDs(items1), itemIDs(items2)...)
		assert.ElementsMatch(t, listKeyIDs, combined)
	})
}
