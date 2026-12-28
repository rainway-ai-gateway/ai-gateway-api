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
	"strings"
	"testing"

	"github.com/rainway-ai-gateway/ai-gateway-api/integration/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type routeTargetBatchView struct {
	ClusterName string `json:"ClusterName"`
	Model       string `json:"Model"`
	Weight      int    `json:"Weight"`
}

type routeRuleBatchView struct {
	Name    string                 `json:"name"`
	Cond    string                 `json:"Cond"`
	Targets []routeTargetBatchView `json:"targets"`
}

type routeTableBatchView struct {
	Type  string               `json:"type"`
	Owner string               `json:"owner"`
	Rules []routeRuleBatchView `json:"rules"`
}

type aiRouteFullBatchView struct {
	Version                  string                         `json:"Version"`
	TargetAffinity           *exportTargetAffinityConf      `json:"TargetAffinity"`
	RouteRules               map[string]routeTableBatchView `json:"RouteRules"`
	ApikeyRouteTableBindings map[string][]string            `json:"ApikeyRouteTableBindings"`
}

type apiKeyRulesReadback struct {
	Description string          `json:"description"`
	RouteRules  json.RawMessage `json:"route_rules"`
}

func rulesBodyBatch(enabled bool, name, model, cluster string, weight int) map[string]interface{} {
	return map[string]interface{}{
		"enabled": enabled,
		"rules": []interface{}{
			map[string]interface{}{
				"name": name,
				"cond": "default_t()",
				"targets": []interface{}{
					map[string]interface{}{"cluster_name": cluster, "model": model, "weight": weight},
				},
				"fallbacks": []interface{}{},
			},
		},
	}
}

func patchKeyRulesBatch(t *testing.T, keyID string, body map[string]interface{}) {
	t.Helper()
	resp, err := testutil.GetClient().Patch("/open-api/v1/api-keys/"+keyID, map[string]interface{}{"route_rules": body})
	require.NoError(t, err)
	testutil.AssertSuccess(t, resp)
}

func patchEntityRulesBatch(t *testing.T, entityID string, body map[string]interface{}) {
	t.Helper()
	resp, err := testutil.GetClient().Patch("/open-api/v1/entities/"+entityID, map[string]interface{}{"route_rules": body})
	require.NoError(t, err)
	testutil.AssertSuccess(t, resp)
}

func fetchAIRouteBatch(t *testing.T, version *string) *testutil.APIResponse {
	t.Helper()
	path := aiRouteExportPath
	if version != nil {
		path += "?version=" + *version
	}
	resp, err := testutil.GetClient().Get(path)
	require.NoError(t, err)
	testutil.AssertSuccess(t, resp)
	return resp
}

func exportAIRouteDataBatch(t *testing.T, version *string) (*aiRouteFullBatchView, *testutil.APIResponse) {
	t.Helper()
	resp := fetchAIRouteBatch(t, version)
	require.NotNil(t, resp.Data)
	require.NotEqual(t, "null", strings.TrimSpace(string(resp.Data)))
	var data aiRouteFullBatchView
	require.NoError(t, json.Unmarshal(resp.Data, &data))
	require.NotEmpty(t, data.Version)
	require.NotNil(t, data.RouteRules)
	require.NotNil(t, data.ApikeyRouteTableBindings)
	require.NotNil(t, data.TargetAffinity)
	return &data, resp
}

func globalTailBatch(t *testing.T, data *aiRouteFullBatchView) []string {
	t.Helper()
	if tbl, ok := data.RouteRules["global_default"]; ok {
		assert.Equal(t, "global", tbl.Type)
		assert.Equal(t, "global", tbl.Owner)
		return []string{"global_default"}
	}
	return nil
}

func strPtrBatch(s string) *string { return &s }

func readAPIKeyRulesBatch(t *testing.T, keyID string) *apiKeyRulesReadback {
	t.Helper()
	resp, err := testutil.GetClient().Get("/open-api/v1/api-keys/" + keyID)
	require.NoError(t, err)
	testutil.AssertSuccess(t, resp)
	var got apiKeyRulesReadback
	require.NoError(t, json.Unmarshal(resp.Data, &got))
	require.NotEmpty(t, got.RouteRules)
	return &got
}

func setupEntityWithRulesBatch(t *testing.T, typeName, parentID, ruleName, model, cluster string) (string, string) {
	t.Helper()
	name := testutil.UniqueEntityName()
	id, err := testutil.CreateEntity(name, typeName, parentID)
	require.NoError(t, err)
	t.Cleanup(func() { _ = testutil.DeleteEntity(id) })
	patchEntityRulesBatch(t, id, rulesBodyBatch(true, ruleName, model, cluster, 100))
	return id, name
}

func setupEntityTypeBatch(t *testing.T, level int) string {
	t.Helper()
	typeName := testutil.UniqueEntityTypeName()
	_, err := testutil.CreateEntityType(typeName, level)
	require.NoError(t, err)
	t.Cleanup(func() { _ = testutil.DeleteEntityType(typeName) })
	return typeName
}

func setupKeyWithRulesBatch(t *testing.T, entityID, ruleName, model, cluster string) (string, string) {
	t.Helper()
	id, key, err := testutil.CreateAPIKeyWithKey(testutil.UniqueName("ak-route"), entityID)
	require.NoError(t, err)
	t.Cleanup(func() { _ = testutil.DeleteAPIKey(id) })
	if ruleName != "" {
		patchKeyRulesBatch(t, id, rulesBodyBatch(true, ruleName, model, cluster, 100))
	}
	return id, key
}

func assertTableFieldsBatch(t *testing.T, tbl routeTableBatchView, wantType, wantOwner, wantRuleName, wantCluster, wantModel string) {
	t.Helper()
	assert.Equal(t, wantType, tbl.Type)
	assert.Equal(t, wantOwner, tbl.Owner)
	require.Len(t, tbl.Rules, 1)
	assert.Equal(t, wantRuleName, tbl.Rules[0].Name)
	assert.Equal(t, "default_t()", tbl.Rules[0].Cond)
	require.Len(t, tbl.Rules[0].Targets, 1)
	assert.Equal(t, wantCluster, tbl.Rules[0].Targets[0].ClusterName)
	assert.Equal(t, wantModel, tbl.Rules[0].Targets[0].Model)
	assert.Equal(t, 100, tbl.Rules[0].Targets[0].Weight)
}

func TestInnerAPI_AiRoute_BatchPreloadRegression(t *testing.T) {
	t.Run("IN-9-007 多级 Entity 共享与三级绑定顺序/字段精确映射", func(t *testing.T) {
		typeP := setupEntityTypeBatch(t, 1)
		typeC := setupEntityTypeBatch(t, 2)
		pCluster, cCluster, kCluster := "cl"+testutil.RandomString(8), "cl"+testutil.RandomString(8), "cl"+testutil.RandomString(8)

		pID, pName := setupEntityWithRulesBatch(t, typeP, "", "rule-p", "modelp", pCluster)
		cID, cName := setupEntityWithRulesBatch(t, typeC, pID, "rule-c", "modelc", cCluster)
		_, k1Key := setupKeyWithRulesBatch(t, cID, "rule-k1", "modelk", kCluster)
		_, k2Key := setupKeyWithRulesBatch(t, cID, "", "", "")

		base, _ := exportAIRouteDataBatch(t, nil)
		gTail := globalTailBatch(t, base)

		keyTblKey, cTblKey, pTblKey := "apikey_"+k1Key, "entity_"+cName, "entity_"+pName
		tblK, ok := base.RouteRules[keyTblKey]
		require.True(t, ok)
		assertTableFieldsBatch(t, tblK, "apikey", k1Key, "rule-k1", kCluster, "modelk")

		tblC, ok := base.RouteRules[cTblKey]
		require.True(t, ok)
		assertTableFieldsBatch(t, tblC, "entity", cName, "rule-c", cCluster, "modelc")

		tblP, ok := base.RouteRules[pTblKey]
		require.True(t, ok)
		assertTableFieldsBatch(t, tblP, "entity", pName, "rule-p", pCluster, "modelp")

		_, k2TblExists := base.RouteRules["apikey_"+k2Key]
		assert.False(t, k2TblExists, "key without route_rules must not produce apikey table")

		wantK1 := append([]string{keyTblKey, cTblKey, pTblKey}, gTail...)
		wantK2 := append([]string{cTblKey, pTblKey}, gTail...)
		assert.Equal(t, wantK1, base.ApikeyRouteTableBindings[k1Key])
		assert.Equal(t, wantK2, base.ApikeyRouteTableBindings[k2Key])
	})

	t.Run("IN-9-008 version 参数矩阵与连续未变更轮询幂等", func(t *testing.T) {
		kCluster := "cl" + testutil.RandomString(8)
		_, kKey := setupKeyWithRulesBatch(t, "", "rule-vm", "modelvm", kCluster)

		v1Data, _ := exportAIRouteDataBatch(t, nil)
		v1 := v1Data.Version
		require.Contains(t, v1Data.ApikeyRouteTableBindings, kKey)

		for _, q := range []*string{nil, strPtrBatch(""), strPtrBatch("00010101000000"), strPtrBatch("not-a-version")} {
			got, _ := exportAIRouteDataBatch(t, q)
			assert.Equal(t, v1, got.Version)
			assert.Equal(t, v1Data.RouteRules, got.RouteRules)
			assert.Equal(t, v1Data.ApikeyRouteTableBindings, got.ApikeyRouteTableBindings)
			assert.Equal(t, v1Data.TargetAffinity, got.TargetAffinity)
		}

		for i := 0; i < 3; i++ {
			resp := fetchAIRouteBatch(t, &v1)
			assert.Equal(t, "null", strings.TrimSpace(string(resp.Data)))
		}
	})

	t.Run("IN-9-009 局部规则变更的版本单调与未改对象隔离", func(t *testing.T) {
		typeP := setupEntityTypeBatch(t, 1)
		typeC := setupEntityTypeBatch(t, 2)
		pCluster, cCluster := "cl"+testutil.RandomString(8), "cl"+testutil.RandomString(8)

		pID, pName := setupEntityWithRulesBatch(t, typeP, "", "rule-p", "modelp", pCluster)
		cID, cName := setupEntityWithRulesBatch(t, typeC, pID, "rule-c", "modelc", cCluster)
		k1ID, k1Key := setupKeyWithRulesBatch(t, cID, "rule-k1", "model1", "cl"+testutil.RandomString(8))
		_, k2Key := setupKeyWithRulesBatch(t, cID, "rule-k2", "model2", "cl"+testutil.RandomString(8))

		b0, _ := exportAIRouteDataBatch(t, nil)

		patchKeyRulesBatch(t, k1ID, rulesBodyBatch(true, "rule-k1", "modelv2a", "cl"+testutil.RandomString(8), 100))
		b1, _ := exportAIRouteDataBatch(t, nil)
		assert.Greater(t, b1.Version, b0.Version)
		assert.Equal(t, "modelv2a", b1.RouteRules["apikey_"+k1Key].Rules[0].Targets[0].Model)
		assert.Equal(t, b0.ApikeyRouteTableBindings, b1.ApikeyRouteTableBindings)
		assert.Equal(t, b0.RouteRules["apikey_"+k2Key], b1.RouteRules["apikey_"+k2Key])
		assert.Equal(t, b0.RouteRules["entity_"+cName], b1.RouteRules["entity_"+cName])
		assert.Equal(t, b0.RouteRules["entity_"+pName], b1.RouteRules["entity_"+pName])
		assert.Equal(t, b0.TargetAffinity, b1.TargetAffinity)

		b2, _ := exportAIRouteDataBatch(t, &b0.Version)
		assert.Equal(t, b1.Version, b2.Version)
		assert.Equal(t, "modelv2a", b2.RouteRules["apikey_"+k1Key].Rules[0].Targets[0].Model)

		resp3 := fetchAIRouteBatch(t, &b1.Version)
		assert.Equal(t, "null", strings.TrimSpace(string(resp3.Data)))

		patchKeyRulesBatch(t, k1ID, rulesBodyBatch(true, "rule-k1", "modelv3b", "cl"+testutil.RandomString(8), 100))
		b4, _ := exportAIRouteDataBatch(t, &b1.Version)
		assert.Greater(t, b4.Version, b1.Version)
		assert.Equal(t, "modelv3b", b4.RouteRules["apikey_"+k1Key].Rules[0].Targets[0].Model)
	})

	t.Run("IN-9-010 悬空 route_rules_id 静默跳过且不中断层级链", func(t *testing.T) {
		typeP := setupEntityTypeBatch(t, 1)
		typeE := setupEntityTypeBatch(t, 2)
		pCluster, eCluster, kaCluster, kbCluster := "cl"+testutil.RandomString(8), "cl"+testutil.RandomString(8), "cl"+testutil.RandomString(8), "cl"+testutil.RandomString(8)

		pID, pName := setupEntityWithRulesBatch(t, typeP, "", "rule-p", "modelp", pCluster)
		eID, eName := setupEntityWithRulesBatch(t, typeE, pID, "rule-e", "modele", eCluster)
		kaID, kaKey := setupKeyWithRulesBatch(t, eID, "rule-ka", "modelka", kaCluster)
		kbID, kbKey := setupKeyWithRulesBatch(t, eID, "rule-kb", "modelkb", kbCluster)

		bBefore, _ := exportAIRouteDataBatch(t, nil)
		require.Contains(t, bBefore.RouteRules, "apikey_"+kaKey)
		require.Contains(t, bBefore.RouteRules, "entity_"+eName)
		require.Contains(t, bBefore.RouteRules, "entity_"+pName)

		db := testutil.OpenDB(t, sm)
		var kaRuleID, kbRuleID, eRuleID int64
		require.NoError(t, db.QueryRow("SELECT route_rules_id FROM api_keys WHERE id = ?", kaID).Scan(&kaRuleID))
		require.NoError(t, db.QueryRow("SELECT route_rules_id FROM api_keys WHERE id = ?", kbID).Scan(&kbRuleID))
		require.NoError(t, db.QueryRow("SELECT route_rules_id FROM entities WHERE entity_id = ?", eID).Scan(&eRuleID))

		restore := func() {
			_, _ = db.Exec("UPDATE api_keys SET route_rules_id = ? WHERE id = ?", kaRuleID, kaID)
			_, _ = db.Exec("UPDATE entities SET route_rules_id = ? WHERE entity_id = ?", eRuleID, eID)
		}
		t.Cleanup(restore)

		var maxID int64
		require.NoError(t, db.QueryRow("SELECT COALESCE(MAX(id), 0) FROM route_rules").Scan(&maxID))
		missingID := maxID + 1000000

		res, err := db.Exec("UPDATE api_keys SET route_rules_id = ? WHERE id = ?", missingID, kaID)
		require.NoError(t, err)
		n, err := res.RowsAffected()
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		gTail := globalTailBatch(t, bBefore)
		aView, _ := exportAIRouteDataBatch(t, nil)
		_, hasKaTable := aView.RouteRules["apikey_"+kaKey]
		assert.False(t, hasKaTable, "dangling key route_rules_id must be skipped")
		assert.Contains(t, aView.RouteRules, "entity_"+eName)
		assert.Contains(t, aView.RouteRules, "entity_"+pName)
		assert.Equal(t, append([]string{"entity_" + eName, "entity_" + pName}, gTail...), aView.ApikeyRouteTableBindings[kaKey])
		assert.Equal(t, append([]string{"apikey_" + kbKey, "entity_" + eName, "entity_" + pName}, gTail...), aView.ApikeyRouteTableBindings[kbKey])

		res, err = db.Exec("UPDATE entities SET route_rules_id = ? WHERE entity_id = ?", missingID+1, eID)
		require.NoError(t, err)
		n, err = res.RowsAffected()
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		bView, _ := exportAIRouteDataBatch(t, nil)
		_, hasKaTable = bView.RouteRules["apikey_"+kaKey]
		_, hasETable := bView.RouteRules["entity_"+eName]
		assert.False(t, hasKaTable)
		assert.False(t, hasETable, "dangling entity route_rules_id must be skipped")
		assert.Contains(t, bView.RouteRules, "entity_"+pName)
		assert.Equal(t, append([]string{"entity_" + pName}, gTail...), bView.ApikeyRouteTableBindings[kaKey])

		restore()
		cView, _ := exportAIRouteDataBatch(t, nil)
		assert.NotEmpty(t, cView.Version)
		assert.Equal(t, bBefore.RouteRules, cView.RouteRules)
		assert.Equal(t, bBefore.ApikeyRouteTableBindings, cView.ApikeyRouteTableBindings)

		var gotKBRuleID int64
		require.NoError(t, db.QueryRow("SELECT route_rules_id FROM api_keys WHERE id = ?", kbID).Scan(&gotKBRuleID))
		assert.Equal(t, kbRuleID, gotKBRuleID)
	})

	t.Run("IN-9-011 PATCH 省略保留、422 回读零变更与导出防泄漏", func(t *testing.T) {
		kCluster := "cl" + testutil.RandomString(8)
		kID, kKey := setupKeyWithRulesBatch(t, "", "rule-keep", "model-keep", kCluster)

		orig := readAPIKeyRulesBatch(t, kID)
		before, _ := exportAIRouteDataBatch(t, nil)

		newDesc := testutil.UniqueName("desc-only")
		resp, err := testutil.GetClient().Patch("/open-api/v1/api-keys/"+kID, map[string]interface{}{"description": newDesc})
		require.NoError(t, err)
		testutil.AssertSuccess(t, resp)

		afterOmit := readAPIKeyRulesBatch(t, kID)
		assert.Equal(t, newDesc, afterOmit.Description)
		require.JSONEq(t, string(orig.RouteRules), string(afterOmit.RouteRules))

		afterOmitExport, _ := exportAIRouteDataBatch(t, nil)
		assert.Equal(t, before.Version, afterOmitExport.Version)
		assert.Equal(t, before.RouteRules, afterOmitExport.RouteRules)
		assert.Equal(t, before.ApikeyRouteTableBindings, afterOmitExport.ApikeyRouteTableBindings)
		assert.Contains(t, afterOmitExport.RouteRules, "apikey_"+kKey)

		badBody := rulesBodyBatch(true, "rule-keep", "model-bad", kCluster, 50)
		resp, err = testutil.GetClient().Patch("/open-api/v1/api-keys/"+kID, map[string]interface{}{"route_rules": badBody})
		require.NoError(t, err)
		testutil.AssertErrCode(t, resp, 422)
		assert.Contains(t, resp.ErrMsg, "weight")

		afterReject := readAPIKeyRulesBatch(t, kID)
		require.JSONEq(t, string(orig.RouteRules), string(afterReject.RouteRules))

		afterRejectExport, _ := exportAIRouteDataBatch(t, nil)
		assert.Equal(t, before.Version, afterRejectExport.Version)
		assert.Equal(t, before.RouteRules, afterRejectExport.RouteRules)
		assert.Equal(t, before.ApikeyRouteTableBindings, afterRejectExport.ApikeyRouteTableBindings)
	})

	t.Run("IN-9-012 删除 Key/Entity 后导出收敛、级联清理与版本幂等", func(t *testing.T) {
		typeE := setupEntityTypeBatch(t, 2)
		eCluster := "cl" + testutil.RandomString(8)
		eID, eName := setupEntityWithRulesBatch(t, typeE, "", "rule-ent", "modelent", eCluster)
		k1ID, k1Key := setupKeyWithRulesBatch(t, eID, "rule-k1", "modelk1", "cl"+testutil.RandomString(8))
		k2ID, k2Key := setupKeyWithRulesBatch(t, eID, "rule-k2", "modelk2", "cl"+testutil.RandomString(8))

		db := testutil.OpenDB(t, sm)
		var eRuleID, k1RuleID, k2RuleID int64
		require.NoError(t, db.QueryRow("SELECT route_rules_id FROM entities WHERE entity_id = ?", eID).Scan(&eRuleID))
		require.NoError(t, db.QueryRow("SELECT route_rules_id FROM api_keys WHERE id = ?", k1ID).Scan(&k1RuleID))
		require.NoError(t, db.QueryRow("SELECT route_rules_id FROM api_keys WHERE id = ?", k2ID).Scan(&k2RuleID))

		routeRuleRowCount := func(id int64) int {
			var cnt int
			require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM route_rules WHERE id = ?", id).Scan(&cnt))
			return cnt
		}

		b0, _ := exportAIRouteDataBatch(t, nil)
		require.Contains(t, b0.RouteRules, "apikey_"+k1Key)
		require.Contains(t, b0.RouteRules, "apikey_"+k2Key)
		require.Contains(t, b0.RouteRules, "entity_"+eName)

		resp, err := testutil.GetClient().Delete("/open-api/v1/api-keys/" + k1ID)
		require.NoError(t, err)
		testutil.AssertSuccess(t, resp)

		b1, _ := exportAIRouteDataBatch(t, nil)
		assert.NotContains(t, b1.RouteRules, "apikey_"+k1Key)
		_, hasK1Binding := b1.ApikeyRouteTableBindings[k1Key]
		assert.False(t, hasK1Binding)
		assert.Contains(t, b1.RouteRules, "apikey_"+k2Key)
		assert.Contains(t, b1.RouteRules, "entity_"+eName, "entity table still referenced by remaining key K2")
		assert.Equal(t, 0, routeRuleRowCount(k1RuleID), "delete K1 must cascade delete its own route_rules row")
		assert.Equal(t, 1, routeRuleRowCount(k2RuleID))
		assert.Equal(t, 1, routeRuleRowCount(eRuleID))
		assert.Greater(t, b1.Version, b0.Version)

		resp, err = testutil.GetClient().Delete("/open-api/v1/api-keys/" + k2ID)
		require.NoError(t, err)
		testutil.AssertSuccess(t, resp)

		b2, _ := exportAIRouteDataBatch(t, nil)
		assert.NotContains(t, b2.RouteRules, "apikey_"+k2Key)
		assert.NotContains(t, b2.RouteRules, "entity_"+eName, "entity table is no longer referenced by any remaining key")
		_, hasK2Binding := b2.ApikeyRouteTableBindings[k2Key]
		assert.False(t, hasK2Binding)
		assert.Equal(t, 0, routeRuleRowCount(k2RuleID))
		assert.Equal(t, 1, routeRuleRowCount(eRuleID), "entity rule row remains until entity itself is deleted")
		assert.Greater(t, b2.Version, b1.Version)

		resp, err = testutil.GetClient().Delete("/open-api/v1/entities/" + eID)
		require.NoError(t, err)
		testutil.AssertSuccess(t, resp)

		b3, _ := exportAIRouteDataBatch(t, nil)
		assert.NotContains(t, b3.RouteRules, "entity_"+eName)
		assert.NotContains(t, b3.RouteRules, "apikey_"+k1Key)
		assert.NotContains(t, b3.RouteRules, "apikey_"+k2Key)
		assert.Equal(t, b2.RouteRules, b3.RouteRules)
		assert.Equal(t, b2.ApikeyRouteTableBindings, b3.ApikeyRouteTableBindings)
		assert.Equal(t, b2.Version, b3.Version, "export content unchanged after removing unreferenced entity row, so MD5 version is idempotent")
		assert.Equal(t, 0, routeRuleRowCount(eRuleID), "delete entity must cascade delete its route_rules row")
	})
}
