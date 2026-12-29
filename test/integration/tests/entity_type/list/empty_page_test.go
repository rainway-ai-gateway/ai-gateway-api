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

	"github.com/rainway-ai-gateway/ai-gateway-api/integration/testutil"
)

func TestEntityType_ListEmptyPaginationParams(t *testing.T) {
	t.Run("ET-2-007 空串分页参数与无参全量等价", func(t *testing.T) {
		t1 := testutil.UniqueEntityTypeName()
		t2 := testutil.UniqueEntityTypeName()
		if _, err := testutil.CreateEntityType(t1, 1); err != nil {
			t.Fatalf("create type %s failed: %v", t1, err)
		}
		if _, err := testutil.CreateEntityType(t2, 2); err != nil {
			t.Fatalf("create type %s failed: %v", t2, err)
		}
		defer testutil.DeleteEntityType(t1)
		defer testutil.DeleteEntityType(t2)

		resp, err := testutil.GetClient().Get("/open-api/v1/entity-types", map[string]string{
			"page": "", "page_size": "",
		})
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		testutil.AssertSuccess(t, resp)
		// Empty ?page=&page_size= must return full list (page=1, page_size=total, total=len(list)) without LIMIT 0,0.
		list, err := testutil.GetDataListField(resp, "list")
		if err != nil {
			t.Fatalf("parse list: %v", err)
		}
		if len(list) == 0 {
			t.Fatalf("expected non-empty full list for ?page=&page_size=, got empty list")
		}
		pagRaw, err := testutil.GetDataField(resp, "pagination")
		if err != nil {
			t.Fatalf("parse pagination: %v", err)
		}
		pag := pagRaw.(map[string]interface{})
		total := int(pag["total"].(float64))
		pageSize := int(pag["page_size"].(float64))
		if total != len(list) || pageSize != total {
			t.Fatalf("expected total==page_size==len(list), got total=%d page_size=%d len=%d", total, pageSize, len(list))
		}
	})
}
