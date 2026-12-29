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

package entity_type

import (
	"testing"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	"github.com/rainway-ai-gateway/ai-gateway-api/lib/xerror"
	modelentity "github.com/rainway-ai-gateway/ai-gateway-api/model/entity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEntityTypeDeleteAction_UsesCountNotListFetch(t *testing.T) {
	// Conflict branch: referenced -> 409 without calling FetchEntityList.
	typ := &fakeDeleteEntityTypeStorager{
		entityType: &modelentity.EntityTypeParam{TypeName: lib.PString("org"), Level: lib.PInt(1)},
	}
	ent := &fakeDeleteRefEntityStorager{
		entities: []*modelentity.EntityParam{{EntityID: lib.PString("entity-1"), Type: lib.PString("org")}},
	}
	setupDeleteTypeManagers(t, typ, ent)

	_, err := EntityTypeDeleteAction(newEntityTypeDeleteRequest("org"))
	require.Error(t, err)
	rr := xerror.Resolve(err)
	require.NotNil(t, rr)
	assert.Equal(t, 409, rr.ErrNo)
	assert.Equal(t, 0, ent.fetchListCalls, "type delete check must use CountEntityList not FetchEntityList")
	assert.Equal(t, 0, typ.deleteCalls)

	// Success branch: unreferenced -> delete succeeds and still zero FetchEntityList calls.
	ent2 := &fakeDeleteRefEntityStorager{}
	setupDeleteTypeManagers(t, typ, ent2)
	_, err = EntityTypeDeleteAction(newEntityTypeDeleteRequest("org"))
	require.NoError(t, err)
	assert.Equal(t, 0, ent2.fetchListCalls)
}
