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

package route_rules

import (
	"context"
	"database/sql"
	"testing"

	_ "github.com/glebarez/go-sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/shared"
	"github.com/rainway-ai-gateway/ai-gateway-api/stateful"
)

func TestFetchAllRouteRules_MatchesFetchByID(t *testing.T) {
	if stateful.DefaultConfig == nil {
		stateful.DefaultConfig = &stateful.Config{}
	}
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)

	_, err = db.Exec(`
CREATE TABLE route_rules (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  type TEXT NOT NULL,
  owner TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 0,
  rules TEXT,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE (type, owner)
);`)
	require.NoError(t, err)

	factory := lib.DBContextFactory(func(ctx context.Context, ops ...*lib.Op) (*lib.DBContext, error) {
		return lib.NewDBContext(ctx, db), nil
	})
	storager := NewRouteRulesStorager(factory)
	ctx := context.Background()

	emptyAll, err := storager.FetchAllRouteRules(ctx)
	require.NoError(t, err)
	assert.NotNil(t, emptyAll)
	assert.Empty(t, emptyAll)

	enabled, disabled := true, false
	cluster, model, fbCluster, fbModel := "c1", "gpt-test", "c2", "gpt-backup"
	weight := 100
	rows := []struct {
		ruleType string
		owner    string
		param    *shared.RouteRulesParam
	}{
		{shared.RouteRulesTypeAPIKey, "ak-1", &shared.RouteRulesParam{
			Enabled: &enabled,
			Rules: []*shared.AiRouteRuleParam{{
				Name:      lib.PString("r1"),
				Cond:      lib.PString("default_t()"),
				Targets:   []*shared.AiRouteTargetParam{{ClusterName: &cluster, Model: &model, Weight: &weight}},
				Fallbacks: []*shared.AiRouteFallbackParam{{ClusterName: &fbCluster, Model: &fbModel}},
			}},
		}},
		{shared.RouteRulesTypeAPIKey, "ak-2", &shared.RouteRulesParam{Enabled: &disabled}},
		{shared.RouteRulesTypeEntity, "ent-1", &shared.RouteRulesParam{Enabled: &enabled, Rules: []*shared.AiRouteRuleParam{{Name: lib.PString("er1")}}}},
		{shared.RouteRulesTypeGlobal, shared.RouteRulesTypeGlobal, &shared.RouteRulesParam{Enabled: &enabled, Rules: []*shared.AiRouteRuleParam{}}},
	}
	for _, row := range rows {
		owner := row.owner
		_, err := storager.CreateRouteRules(ctx, row.ruleType, &owner, row.param)
		require.NoError(t, err)
	}

	all, err := storager.FetchAllRouteRules(ctx)
	require.NoError(t, err)
	require.Len(t, all, len(rows))

	seen := make(map[int64]bool, len(all))
	for _, item := range all {
		require.NotNil(t, item)
		require.NotNil(t, item.ID)
		require.NotZero(t, *item.ID)
		assert.False(t, seen[*item.ID], "duplicate id %d", *item.ID)
		seen[*item.ID] = true

		single, err := storager.FetchRouteRulesByID(ctx, *item.ID)
		require.NoError(t, err)
		assert.Equal(t, single, item)
	}
}
