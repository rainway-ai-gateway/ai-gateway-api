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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rainway-ai-gateway/ai-gateway-api/integration/testutil"
)

func TestEntity_DeleteCountRegression(t *testing.T) {
	t.Run("E-6-005 子节点/挂载存在性计数归因与拒绝后零变更", func(t *testing.T) {
		tL1 := testutil.UniqueEntityTypeName()
		tL2 := testutil.UniqueEntityTypeName()
		_, err := testutil.CreateEntityType(tL1, 1)
		require.NoError(t, err)
		_, err = testutil.CreateEntityType(tL2, 2)
		require.NoError(t, err)

		createEnt := func(name, typ, parent string) string {
			id, err := testutil.CreateEntity(name, typ, parent)
			require.NoError(t, err)
			return id
		}

		p0 := createEnt(testutil.UniqueEntityName(), tL1, "")
		c0 := createEnt(testutil.UniqueEntityName(), tL2, p0)
		p1 := createEnt(testutil.UniqueEntityName(), tL1, "")
		c1IDs := []string{
			createEnt(testutil.UniqueEntityName(), tL2, p1),
			createEnt(testutil.UniqueEntityName(), tL2, p1),
			createEnt(testutil.UniqueEntityName(), tL2, p1),
		}
		e2 := createEnt(testutil.UniqueEntityName(), tL1, "")
		p2 := createEnt(testutil.UniqueEntityName(), tL1, "")
		apiKeyID, err := testutil.CreateAPIKey(testutil.UniqueAPIKeyDesc(), e2)
		require.NoError(t, err)

		t.Cleanup(func() {
			_ = testutil.DeleteAPIKey(apiKeyID)
			for _, id := range append(append([]string{}, c1IDs...), c0) {
				_ = testutil.DeleteEntity(id)
			}
			for _, id := range []string{p0, p1, e2, p2} {
				_ = testutil.DeleteEntity(id)
			}
			_ = testutil.DeleteEntityType(tL2)
			_ = testutil.DeleteEntityType(tL1)
		})

		// 1. P1 has 3 children -> 409, readback P1 and children unchanged.
		resp, err := testutil.GetClient().Delete("/open-api/v1/entities/" + p1)
		require.NoError(t, err)
		require.Equal(t, 409, resp.ErrNum, resp.ErrMsg)
		assert.Contains(t, resp.ErrMsg, "entity has children")

		detP1, err := testutil.GetClient().Get("/open-api/v1/entities/" + p1)
		require.NoError(t, err)
		testutil.AssertSuccess(t, detP1)
		chList, err := testutil.GetClient().Get("/open-api/v1/entities", map[string]string{
			"type": tL2, "parent_id": p1, "page": "1", "page_size": "20",
		})
		require.NoError(t, err)
		testutil.AssertSuccess(t, chList)
		testutil.AssertPagination(t, chList, 1, 20, 3)
		rawCh, err := testutil.GetDataListField(chList, "list")
		require.NoError(t, err)
		chIDs := make([]string, 0, len(rawCh))
		for _, item := range rawCh {
			chIDs = append(chIDs, item.(map[string]interface{})["id"].(string))
		}
		assert.ElementsMatch(t, c1IDs, chIDs)

		// 2. E2 has no children (even though P0/P1 have children!) but has API key mounted -> 409 associated api-keys.
		resp, err = testutil.GetClient().Delete("/open-api/v1/entities/" + e2)
		require.NoError(t, err)
		require.Equal(t, 409, resp.ErrNum, resp.ErrMsg)
		assert.Contains(t, resp.ErrMsg, "associated api-keys")

		detE2, err := testutil.GetClient().Get("/open-api/v1/entities/" + e2)
		require.NoError(t, err)
		testutil.AssertSuccess(t, detE2)
		detKey, err := testutil.GetClient().Get("/open-api/v1/api-keys/" + apiKeyID)
		require.NoError(t, err)
		testutil.AssertSuccess(t, detKey)
		entMounted, err := testutil.GetDataField(detKey, "entity_id")
		require.NoError(t, err)
		assert.Equal(t, e2, entMounted)

		// 3. P2 has no own children (others have children) -> must delete 200 (proves ParentID filter in COUNT exact).
		resp, err = testutil.GetClient().Delete("/open-api/v1/entities/" + p2)
		require.NoError(t, err)
		require.Equal(t, 200, resp.ErrNum, resp.ErrMsg)
		resp, err = testutil.GetClient().Get("/open-api/v1/entities/" + p2)
		require.NoError(t, err)
		testutil.AssertErrCode(t, resp, 404)
	})
}
