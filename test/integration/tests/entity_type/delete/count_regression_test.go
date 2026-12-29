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

package entity_type_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rainway-ai-gateway/ai-gateway-api/integration/testutil"
)

func TestEntityType_DeleteCountRegression(t *testing.T) {
	t.Run("ET-5-004 类型引用计数归因与 409 回读零变更", func(t *testing.T) {
		t1 := testutil.UniqueEntityTypeName()
		t2 := testutil.UniqueEntityTypeName()
		_, err := testutil.CreateEntityType(t1, 1)
		require.NoError(t, err)
		_, err = testutil.CreateEntityType(t2, 1)
		require.NoError(t, err)

		entID, err := testutil.CreateEntity(testutil.UniqueEntityName(), t2, "")
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = testutil.DeleteEntity(entID)
			_ = testutil.DeleteEntityType(t2)
			_ = testutil.DeleteEntityType(t1)
		})

		// T1 has no own references (T2 has) -> delete T1 succeeds 200, GET T1 404.
		resp, err := testutil.GetClient().Delete("/open-api/v1/entity-types/" + t1)
		require.NoError(t, err)
		require.Equal(t, 200, resp.ErrNum, resp.ErrMsg)
		resp, err = testutil.GetClient().Get("/open-api/v1/entity-types/" + t1)
		require.NoError(t, err)
		testutil.AssertErrCode(t, resp, 404)

		// T2 has reference -> two consecutive DELETEs both 409 with zero state change.
		for i := 0; i < 2; i++ {
			resp, err = testutil.GetClient().Delete("/open-api/v1/entity-types/" + t2)
			require.NoError(t, err)
			require.Equal(t, 409, resp.ErrNum, resp.ErrMsg)
			assert.Contains(t, resp.ErrMsg, "associated entities")

			tResp, err := testutil.GetClient().Get("/open-api/v1/entity-types/" + t2)
			require.NoError(t, err)
			testutil.AssertSuccess(t, tResp)
			tn, err := testutil.GetDataField(tResp, "type_name")
			require.NoError(t, err)
			assert.Equal(t, t2, tn)

			eResp, err := testutil.GetClient().Get("/open-api/v1/entities/" + entID)
			require.NoError(t, err)
			testutil.AssertSuccess(t, eResp)
			et, err := testutil.GetDataField(eResp, "type")
			require.NoError(t, err)
			assert.Equal(t, t2, et)
		}
	})
}
