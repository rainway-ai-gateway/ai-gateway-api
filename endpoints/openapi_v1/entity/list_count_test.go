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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	modelentity "github.com/rainway-ai-gateway/ai-gateway-api/model/entity"
	"github.com/rainway-ai-gateway/ai-gateway-api/stateful/container"
)

type listCountEndpointStorager struct {
	modelentity.EntityStorager
	list       []*modelentity.EntityParam
	count      int64
	countErr   error
	listCalls  int
	countCalls int
	gotListF   *modelentity.EntityFilter
	gotCountF  *modelentity.EntityFilter
}

func (s *listCountEndpointStorager) FetchEntityList(ctx context.Context, filter *modelentity.EntityFilter) ([]*modelentity.EntityParam, error) {
	s.listCalls++
	s.gotListF = filter
	return s.list, nil
}

func (s *listCountEndpointStorager) CountEntityList(ctx context.Context, filter *modelentity.EntityFilter) (int64, error) {
	s.countCalls++
	s.gotCountF = filter
	return s.count, s.countErr
}

func runListCountAction(t *testing.T, rawQuery string, st *listCountEndpointStorager) (*EntityListResponse, error) {
	t.Helper()
	old := container.EntityManager
	container.EntityManager = modelentity.NewEntityManager(&fakeDeleteTxn{}, st, nil, nil, nil, nil, nil)
	t.Cleanup(func() { container.EntityManager = old })

	req := httptest.NewRequest("GET", "/open-api/v1/entities?"+rawQuery, nil)
	got, err := EntityListAction(req)
	if err != nil {
		return nil, err
	}
	resp, ok := got.(*EntityListResponse)
	require.True(t, ok)
	return resp, nil
}

func TestEntityListAction_PaginationCountAndUnboundedContract(t *testing.T) {
	// Explicit pagination: total comes from CountEntityList, not len(list) or second fetch.
	st := &listCountEndpointStorager{
		list: []*modelentity.EntityParam{
			{EntityID: lib.PString("e-a"), Name: lib.PString("name-a"), Type: lib.PString("dep")},
		},
		count: 57,
	}
	resp, err := runListCountAction(t, "page=2&page_size=5&type=dep", st)
	require.NoError(t, err)
	assert.Equal(t, 1, st.listCalls)
	assert.Equal(t, 1, st.countCalls)
	assert.Equal(t, 57, resp.Pagination.Total)
	assert.Equal(t, 2, resp.Pagination.Page)
	assert.Equal(t, 5, resp.Pagination.PageSize)
	require.NotNil(t, st.gotListF.Page)
	assert.Equal(t, 2, *st.gotListF.Page)
	require.NotNil(t, st.gotListF.Type)
	assert.Equal(t, "dep", *st.gotListF.Type)
	require.NotNil(t, st.gotCountF.Type)
	assert.Equal(t, "dep", *st.gotCountF.Type)

	// Unpaginated (no page/page_size): returns full list, CountEntityList NOT called, page_size=total.
	st2 := &listCountEndpointStorager{
		list: []*modelentity.EntityParam{
			{EntityID: lib.PString("e-1")}, {EntityID: lib.PString("e-2")}, {EntityID: lib.PString("e-3")},
		},
	}
	resp2, err := runListCountAction(t, "", st2)
	require.NoError(t, err)
	assert.Equal(t, 1, st2.listCalls)
	assert.Equal(t, 0, st2.countCalls, "unpaginated full list must not trigger an extra count query")
	assert.Nil(t, st2.gotListF.Page)
	assert.Nil(t, st2.gotListF.PageSize)
	assert.Equal(t, 1, resp2.Pagination.Page)
	assert.Equal(t, 3, resp2.Pagination.PageSize)
	assert.Equal(t, 3, resp2.Pagination.Total)

	// Empty unpaginated returns JSON list=[] (not null), total=0.
	st3 := &listCountEndpointStorager{list: nil}
	resp3, err := runListCountAction(t, "", st3)
	require.NoError(t, err)
	require.NotNil(t, resp3.List)
	assert.Len(t, resp3.List, 0)
	assert.Equal(t, 0, resp3.Pagination.Total)
	raw, err := json.Marshal(resp3)
	require.NoError(t, err)
	var decoded map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.IsType(t, []interface{}{}, decoded["list"])
}

func TestEntityListAction_ClampAndTypeParentEmptyIgnored(t *testing.T) {
	st := &listCountEndpointStorager{count: 0}
	_, err := runListCountAction(t, "page=0&page_size=500", st)
	require.NoError(t, err, "entity list clamps invalid pagination rather than returning 422")
	require.NotNil(t, st.gotListF.Page)
	assert.Equal(t, 1, *st.gotListF.Page)
	require.NotNil(t, st.gotListF.PageSize)
	assert.Equal(t, 100, *st.gotListF.PageSize)
	assert.Nil(t, st.gotListF.Type)

	emptyType, err := runListCountAction(t, "type=&parent_id=", st)
	require.NoError(t, err)
	assert.Nil(t, st.gotListF.Type, "empty type treated as no filter")
	assert.Nil(t, st.gotListF.ParentID, "empty parent_id treated as no filter")
	_ = emptyType

	// ?page=&page_size= empty strings must be treated as omitted (filter pointers cleared, no DAO LIMIT 0,0).
	stEmptyPg := &listCountEndpointStorager{list: []*modelentity.EntityParam{{EntityID: lib.PString("e-x")}, {EntityID: lib.PString("e-y")}}}
	respEmpty, err := runListCountAction(t, "page=&page_size=", stEmptyPg)
	require.NoError(t, err)
	assert.Nil(t, stEmptyPg.gotListF.Page, "empty page must clear bound 0 pointer")
	assert.Nil(t, stEmptyPg.gotListF.PageSize, "empty page_size must clear bound 0 pointer")
	assert.Equal(t, 0, stEmptyPg.countCalls)
	assert.Equal(t, 2, respEmpty.Pagination.Total)
	assert.Equal(t, 2, respEmpty.Pagination.PageSize)
}

type fakeTypeLookupForEntityCreate struct {
	modelentity.EntityTypeStorager
	entityType *modelentity.EntityTypeParam
}

func (f *fakeTypeLookupForEntityCreate) FetchEntityType(ctx context.Context, filter *modelentity.EntityTypeFilter) (*modelentity.EntityTypeParam, error) {
	return f.entityType, nil
}

func TestEntityCreateAction_DuplicateCheckUsesCount(t *testing.T) {
	oldTypeStore := container.EntityTypeStorager
	container.EntityTypeStorager = &fakeTypeLookupForEntityCreate{
		entityType: &modelentity.EntityTypeParam{TypeName: lib.PString("dep"), Level: lib.PInt(1)},
	}
	t.Cleanup(func() { container.EntityTypeStorager = oldTypeStore })

	// Existing duplicate count > 0 -> duplicate error and FetchEntityList never used.
	st := &listCountEndpointStorager{count: 1}
	oldMgr := container.EntityManager
	container.EntityManager = modelentity.NewEntityManager(&fakeDeleteTxn{}, st, nil, nil, nil, nil, nil)
	t.Cleanup(func() { container.EntityManager = oldMgr })

	newReq := func() *http.Request {
		return httptest.NewRequest("POST", "/open-api/v1/entities", bytes.NewBufferString(`{"name":"dup-name","type":"dep"}`))
	}
	_, err := EntityCreateAction(newReq())
	require.Error(t, err)
	assert.Equal(t, 1, st.countCalls)
	assert.Equal(t, 0, st.listCalls, "duplicate check must not call FetchEntityList")
	require.NotNil(t, st.gotCountF.Name)
	assert.Equal(t, "dup-name", *st.gotCountF.Name)
	require.NotNil(t, st.gotCountF.Type)
	assert.Equal(t, "dep", *st.gotCountF.Type)

	// Count DB error propagated as-is.
	sentinel := errors.New("entity count failure")
	st.countErr = sentinel
	_, err = EntityCreateAction(newReq())
	require.Error(t, err)
	assert.ErrorIs(t, err, sentinel)
}
