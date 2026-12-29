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

package dao

import (
	"context"
	"database/sql"
	"testing"

	_ "github.com/glebarez/go-sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	"github.com/rainway-ai-gateway/ai-gateway-api/stateful"
	"github.com/rainway-ai-gateway/ai-gateway-api/storage/rdb/internal/dao/internal"
)

func TestQueryListMap_ProjectionAndWhere(t *testing.T) {
	if stateful.DefaultConfig == nil {
		stateful.DefaultConfig = &stateful.Config{}
	}
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE t_sample (id INTEGER PRIMARY KEY, name TEXT, big TEXT);
		INSERT INTO t_sample (id, name, big) VALUES (1, 'alpha', 'xxx'), (2, 'beta', 'yyy');`)
	require.NoError(t, err)
	dbCtx := lib.NewDBContext(context.Background(), db)

	// Project only id, filter by name like: big field stays zero-value, WHERE applied.
	rows := []*struct {
		ID   int64  `db:"id"`
		Name string `db:"name"`
		Big  string `db:"big"`
	}{}
	err = internal.QueryListMap(dbCtx, "t_sample",
		map[string]interface{}{"name like": "al%"}, []string{"id"}, &rows)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, int64(1), rows[0].ID)

	// fields=nil selects all columns.
	all := []*struct {
		ID  int64  `db:"id"`
		Big string `db:"big"`
	}{}
	err = internal.QueryListMap(dbCtx, "t_sample", nil, nil, &all)
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.Equal(t, "yyy", all[1].Big)
}

func TestTAPIKeyListByMapAndCountByMap_NoConditionLoss(t *testing.T) {
	if stateful.DefaultConfig == nil {
		stateful.DefaultConfig = &stateful.Config{}
	}
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE api_keys (
		inner_id INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT, enable INTEGER, api_key TEXT, api_key_hash TEXT,
		key_suffix TEXT, description TEXT, unlimited_quota INTEGER, product_name TEXT, expired_time INTEGER DEFAULT -1,
		allowed_models TEXT, subnet TEXT, entity_id TEXT, quota_plan_id INTEGER, rate_limit_policy_id INTEGER,
		route_rules_id INTEGER, created_at DATETIME DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	INSERT INTO api_keys (id, enable, product_name) VALUES ('k1', 1, 'P1'), ('k2', 0, 'P1'), ('k3', 1, 'OTHER');`)
	require.NoError(t, err)
	dbCtx := lib.NewDBContext(context.Background(), db)

	prod := "P1"
	base := &TAPIKeyParam{ProductName: &prod}
	p, ps := 2, 1
	extra := &TAPIKeyListExtraCond{SortBy: "id", SortOrder: "desc", Page: &p, PageSize: &ps}

	whereMap, matchNone, err := TAPIKeyBuildListWhere(dbCtx, base, extra, true)
	require.NoError(t, err)
	assert.False(t, matchNone)
	// Page=2, PageSize=1 on id desc for P1 (k2, k1) -> second page is k1.
	rows, err := TAPIKeyListByMap(dbCtx, whereMap)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "k1", rows[0].ID)

	// Caller map is not mutated by CountByMap and count ignores _limit/_orderby.
	snapshot := len(whereMap)
	_, hasOrderBy := whereMap["_orderby"]
	_, hasLimit := whereMap["_limit"]
	assert.True(t, hasOrderBy)
	assert.True(t, hasLimit)
	cnt, err := TAPIKeyCountByMap(dbCtx, whereMap)
	require.NoError(t, err)
	assert.Equal(t, int64(2), cnt, "P1 has 2 rows regardless of page=2,page_size=1")
	assert.Equal(t, snapshot, len(whereMap), "caller's whereMap must not be mutated")

	// Positive associated filter with empty pre-query set yields matchNone=true.
	_, err = db.Exec(`CREATE TABLE quota_plans (id INTEGER PRIMARY KEY, unlimited INTEGER NOT NULL DEFAULT 0)`)
	require.NoError(t, err)
	tru := true
	mnMap, mn, err := TAPIKeyBuildListWhere(dbCtx, base, &TAPIKeyListExtraCond{QuotaPlanUnlimited: &tru}, true)
	require.NoError(t, err)
	assert.True(t, mn)
	assert.Nil(t, mnMap)

	// False associated filter on empty pre-query set produces COALESCE(col,0) in [0] (NULL-only semantics).
	fls := false
	mnMap, mn, err = TAPIKeyBuildListWhere(dbCtx, base, &TAPIKeyListExtraCond{QuotaPlanUnlimited: &fls}, false)
	require.NoError(t, err)
	assert.False(t, mn)
	assert.Contains(t, mnMap, "COALESCE(quota_plan_id,0) in")
	assert.NotContains(t, mnMap, "_orderby")
	assert.NotContains(t, mnMap, "_limit")
}
