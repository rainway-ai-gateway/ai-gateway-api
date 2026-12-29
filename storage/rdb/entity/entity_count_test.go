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

package entity

import (
	"context"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/entity"
	"github.com/rainway-ai-gateway/ai-gateway-api/storage/rdb/internal/dao"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCountEntityList_IgnoresPageAndMatchesFilters(t *testing.T) {
	storager, db := setupTestStoragerWithDB(t)
	ctx := context.Background()

	parent := "ent-parent"
	seed := []struct {
		id, name, typ string
		parentID      *string
	}{
		{"e-1", "alpha-name", "dep", nil},
		{"e-2", "beta-name", "dep", &parent},
		{"e-3", "gamma-name", "dep", &parent},
		{"e-4", "delta-name", "team", nil},
		{"e-5", "epsilon", "team", nil},
	}
	for _, s := range seed {
		id, name, typ := s.id, s.name, s.typ
		_, err := storager.CreateEntity(ctx, &entity.EntityParam{
			EntityID: &id, Name: &name, Type: &typ, ParentID: s.parentID,
		})
		require.NoError(t, err)
	}

	page, size := 2, 1
	cnt, err := storager.CountEntityList(ctx, &entity.EntityFilter{Type: lib.PString("dep"), Page: &page, PageSize: &size})
	require.NoError(t, err)
	assert.Equal(t, int64(3), cnt)

	// List with same filter+page returns only 1 row -> count ignores pagination.
	list, err := storager.FetchEntityList(ctx, &entity.EntityFilter{Type: lib.PString("dep"), Page: &page, PageSize: &size})
	require.NoError(t, err)
	assert.Len(t, list, 1)

	// Default ordering is id ASC even when name order differs.
	allList, err := storager.FetchEntityList(ctx, &entity.EntityFilter{})
	require.NoError(t, err)
	gotIDs := []string{}
	for _, item := range allList {
		gotIDs = append(gotIDs, *item.EntityID)
	}
	assert.Equal(t, []string{"e-1", "e-2", "e-3", "e-4", "e-5"}, gotIDs)

	// Exact name filter (not LIKE substring).
	nameSub := "alpha"
	cnt, err = storager.CountEntityList(ctx, &entity.EntityFilter{Name: &nameSub})
	require.NoError(t, err)
	assert.Equal(t, int64(0), cnt, "name must remain exact equality not substring")
	nameExact := "alpha-name"
	cnt, err = storager.CountEntityList(ctx, &entity.EntityFilter{Name: &nameExact})
	require.NoError(t, err)
	assert.Equal(t, int64(1), cnt)

	// ParentID filter and nil filter count.
	cnt, err = storager.CountEntityList(ctx, &entity.EntityFilter{ParentID: &parent})
	require.NoError(t, err)
	assert.Equal(t, int64(2), cnt)
	cnt, err = storager.CountEntityList(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, int64(5), cnt)

	// EntityIDs non-empty and non-nil empty slice handling (no `IN ()` error).
	cnt, err = storager.CountEntityList(ctx, &entity.EntityFilter{EntityIDs: []string{"e-1", "e-3"}})
	require.NoError(t, err)
	assert.Equal(t, int64(2), cnt)
	cnt, err = storager.CountEntityList(ctx, &entity.EntityFilter{EntityIDs: []string{}})
	require.NoError(t, err)
	assert.Equal(t, int64(5), cnt, "non-nil empty EntityIDs ignored consistently with param mapping")

	// entityFilterToParam never mutates caller EntityIDs slice and Update/Delete param OrderBy stays nil.
	f := &entity.EntityFilter{EntityID: lib.PString("e-1")}
	wp := entityFilterToParam(f)
	require.NotNil(t, wp)
	assert.Nil(t, wp.OrderBy)
	_ = db

	// TEntityCount has SQL access metric increment of exactly 1.
	before := entityCountSQLMetric(t)
	dbCtx, err := storager.dbCtxFactory(ctx)
	require.NoError(t, err)
	daoCnt, err := dao.TEntityCount(dbCtx, &dao.TEntityParam{Type: lib.PString("dep"), Limit: []uint{0, 1}, OrderBy: lib.PString("name desc")})
	require.NoError(t, err)
	assert.Equal(t, int64(3), daoCnt)
	after := entityCountSQLMetric(t)
	assert.Equal(t, float64(1), after-before, "TEntityCount must report exactly one sql_access metric")

	// TEntityCount also ignores non-nil empty EntityIDs when passed directly to DAO.
	daoCnt, err = dao.TEntityCount(dbCtx, &dao.TEntityParam{EntityIDs: []string{}})
	require.NoError(t, err)
	assert.Equal(t, int64(5), daoCnt)
}

func entityCountSQLMetric(t *testing.T) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	var sum float64
	for _, mf := range families {
		if mf.GetName() != "sql_access" {
			continue
		}
		for _, m := range mf.GetMetric() {
			labelSQL := ""
			for _, lp := range m.GetLabel() {
				if lp.GetName() == "sql" {
					labelSQL = strings.ToLower(lp.GetValue())
				}
			}
			if strings.Contains(labelSQL, "count(*)") && strings.Contains(labelSQL, "entities") {
				sum += m.GetCounter().GetValue()
			}
		}
	}
	return sum
}
