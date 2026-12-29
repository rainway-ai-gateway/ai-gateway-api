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

func TestFetchRouteRulesByIDs(t *testing.T) {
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

	enabled := true
	cluster := "c1"
	model := "gpt-test"
	weight := 100
	for i, owner := range []string{"ak-1", "ak-2", "ak-3"} {
		ruleType := shared.RouteRulesTypeAPIKey
		_, err := storager.CreateRouteRules(ctx, ruleType, &owner, &shared.RouteRulesParam{
			Enabled: &enabled,
			Rules: []*shared.AiRouteRuleParam{{
				Name:    lib.PString("r" + string(rune('1'+i))),
				Targets: []*shared.AiRouteTargetParam{{ClusterName: &cluster, Model: &model, Weight: &weight}},
			}},
		})
		require.NoError(t, err)
	}

	single1, err := storager.FetchRouteRulesByID(ctx, 1)
	require.NoError(t, err)
	require.NotNil(t, single1)

	got, err := storager.FetchRouteRulesByIDs(ctx, []int64{1, 3, 999})
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, single1, got[1])
	require.NotNil(t, got[3])
	assert.Equal(t, int64(3), *got[3].ID)
	require.Len(t, got[3].Rules, 1)
	assert.Equal(t, "r3", *got[3].Rules[0].Name)

	emptyGot, err := storager.FetchRouteRulesByIDs(ctx, nil)
	require.NoError(t, err)
	assert.NotNil(t, emptyGot)
	assert.Empty(t, emptyGot)
}
