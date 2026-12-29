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

package entity

import (
	"testing"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	"github.com/rainway-ai-gateway/ai-gateway-api/lib/xerror"
	modelentity "github.com/rainway-ai-gateway/ai-gateway-api/model/entity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEntityDeleteAction_ChildCheckUsesCountNotListFetch(t *testing.T) {
	ent := &fakeDeleteEntityStorager{
		entity:   &modelentity.EntityParam{EntityID: lib.PString("parent-1"), Name: lib.PString("parent")},
		children: []*modelentity.EntityParam{{EntityID: lib.PString("child-1")}},
	}
	key := &fakeDeleteAPIKeyStorager{}
	setupDeleteManagers(t, ent, key)

	_, err := EntityDeleteAction(newEntityDeleteRequest("parent-1"))
	require.Error(t, err)
	rr := xerror.Resolve(err)
	require.NotNil(t, rr)
	assert.Equal(t, 409, rr.ErrNo)
	assert.Contains(t, rr.Msg, "entity has children")
	assert.Equal(t, 0, ent.listCalls, "child existence check must not call FetchEntityList")
	assert.Equal(t, 0, ent.deleteCalls, "conflict must not trigger deletion")

	// No children and no mounted keys -> proceeds to delete via manager cleanly.
	ent.children = nil
	_, err = EntityDeleteAction(newEntityDeleteRequest("parent-1"))
	require.NoError(t, err)
	assert.Positive(t, ent.deleteCalls)
}
