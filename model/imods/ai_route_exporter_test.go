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

package imods

import (
	"context"
	"errors"
	"testing"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/api_key"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/entity"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/iversion_control"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/shared"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/target_affinity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestAIRouteExporter() *AIRouteExporter {
	return NewAIRouteExporter(
		&fakeAPIKeyStorager{},
		&fakeEntityStorager{},
		&fakeRouteRulesStorager{},
		newTestTargetAffinityManager(),
		iversion_control.NewVersionControllerManager(&fakeTxn{}, &fakeVersionControlStorager{}),
	)
}

// fakeTargetAffinityStorager stubs the singleton affinity settings storage.
type fakeTargetAffinityStorager struct {
	row *target_affinity.Row
	err error
}

func (f *fakeTargetAffinityStorager) Get(ctx context.Context) (*target_affinity.Row, error) {
	return f.row, f.err
}

func (f *fakeTargetAffinityStorager) Upsert(ctx context.Context, row *target_affinity.Row) error {
	f.row = row
	return f.err
}

// newTestTargetAffinityManager builds a real manager over the stub storage so
// the exporter's generator reads the same defaults/conversion path as
// production.
func newTestTargetAffinityManager() *target_affinity.TargetAffinityManager {
	return target_affinity.NewTargetAffinityManager(&fakeTxn{}, &fakeTargetAffinityStorager{})
}

func TestNewAIRouteExporter(t *testing.T) {
	e := newTestAIRouteExporter()
	assert.NotNil(t, e)
}

func TestAIRouteExporter_ConfigExport(t *testing.T) {
	setupState()
	ctx := context.Background()

	versionStore := &fakeVersionControlStorager{
		upsertFn: func(ctx context.Context, css *iversion_control.ExportData) (string, error) {
			return "v-ai-route-1", nil
		},
	}

	apiKeyStore := &fakeAPIKeyStorager{
		fetchListFn: func(ctx context.Context, filter *api_key.APIKeyFilter) ([]*api_key.APIKeyParam, error) {
			return []*api_key.APIKeyParam{
				{
					ID:  lib.PString("key-1"),
					Key: lib.PString("ak-key-1"),
				},
			}, nil
		},
	}

	entityStore := &fakeEntityStorager{
		listFn: func(ctx context.Context, filter *entity.EntityFilter) ([]*entity.EntityParam, error) {
			return nil, nil
		},
	}

	routeRulesStore := &fakeRouteRulesStorager{
		fetchFn: func(ctx context.Context, ruleType string, owner *string) (*shared.RouteRulesParam, error) {
			if ruleType == shared.RouteRulesTypeGlobal {
				enabled := true
				return &shared.RouteRulesParam{
					Enabled: &enabled,
					Rules:   []*shared.AiRouteRuleParam{},
				}, nil
			}
			return nil, nil
		},
	}

	e := NewAIRouteExporter(
		apiKeyStore,
		entityStore,
		routeRulesStore,
		newTestTargetAffinityManager(),
		iversion_control.NewVersionControllerManager(&fakeTxn{}, versionStore),
	)

	conf, err := e.ConfigExport(ctx, "")
	require.NoError(t, err)
	require.NotNil(t, conf)
	assert.Equal(t, "v-ai-route-1", conf.Version)

	conf2, err := e.ConfigExport(ctx, "v-ai-route-1")
	require.NoError(t, err)
	assert.Nil(t, conf2)
}

func TestAIRouteExporter_ConfigExport_Error(t *testing.T) {
	setupState()
	ctx := context.Background()

	apiKeyStore := &fakeAPIKeyStorager{
		fetchListFn: func(ctx context.Context, filter *api_key.APIKeyFilter) ([]*api_key.APIKeyParam, error) {
			return nil, errors.New("fetch failed")
		},
	}

	e := newTestAIRouteExporter()
	e.apiKeyStorager = apiKeyStore

	conf, err := e.ConfigExport(ctx, "")
	require.Error(t, err)
	assert.Nil(t, conf)
}

func TestAIRouteExporter_AIRouteGenerator(t *testing.T) {
	setupState()
	ctx := context.Background()

	routeRulesID := int64(100)
	entityRouteRulesID := int64(200)
	apiKey := "ak-key-1"
	entityID := "entity-1"

	apiKeyStore := &fakeAPIKeyStorager{
		fetchListFn: func(ctx context.Context, filter *api_key.APIKeyFilter) ([]*api_key.APIKeyParam, error) {
			return []*api_key.APIKeyParam{
				{
					ID:           lib.PString("key-1"),
					Key:          &apiKey,
					EntityID:     &entityID,
					RouteRulesID: &routeRulesID,
				},
			}, nil
		},
	}

	entityStore := &fakeEntityStorager{
		listFn: func(ctx context.Context, filter *entity.EntityFilter) ([]*entity.EntityParam, error) {
			return []*entity.EntityParam{
				{
					EntityID:     lib.PString(entityID),
					Name:         lib.PString("team-a"),
					RouteRulesID: &entityRouteRulesID,
				},
			}, nil
		},
	}

	routeRulesStore := &fakeRouteRulesStorager{
		fetchFn: func(ctx context.Context, ruleType string, owner *string) (*shared.RouteRulesParam, error) {
			if ruleType == shared.RouteRulesTypeGlobal {
				enabled := true
				return &shared.RouteRulesParam{
					Enabled: &enabled,
					Rules:   []*shared.AiRouteRuleParam{},
				}, nil
			}
			return nil, nil
		},
		allFn: func(ctx context.Context) ([]*shared.RouteRulesParam, error) {
			enabled := true
			name := "rule-1"
			cluster := "cluster-1"
			model := "gpt-4"
			weight := 100
			newParam := func(id int64) *shared.RouteRulesParam {
				return &shared.RouteRulesParam{
					ID:      &id,
					Enabled: &enabled,
					Rules: []*shared.AiRouteRuleParam{
						{
							Name: &name,
							Cond: lib.PString("default_t()"),
							Targets: []*shared.AiRouteTargetParam{
								{
									ClusterName: &cluster,
									Model:       &model,
									Weight:      &weight,
								},
							},
						},
					},
				}
			}
			return []*shared.RouteRulesParam{newParam(routeRulesID), newParam(entityRouteRulesID)}, nil
		},
	}

	e := NewAIRouteExporter(
		apiKeyStore,
		entityStore,
		routeRulesStore,
		newTestTargetAffinityManager(),
		iversion_control.NewVersionControllerManager(&fakeTxn{}, &fakeVersionControlStorager{}),
	)

	data, err := e.AIRouteGenerator(ctx)
	require.NoError(t, err)
	require.NotNil(t, data)
	assert.Equal(t, ConfigTopicProductAIRoute, data.Topic)

	conf := data.DataWithoutVersion.(*AiRouteDataExport)
	assert.Contains(t, conf.RouteRules, "apikey_ak-key-1")
	assert.Contains(t, conf.RouteRules, "entity_team-a")
	assert.Contains(t, conf.RouteRules, "global_default")
	assert.Contains(t, conf.ApikeyRouteTableBindings, apiKey)
	assert.Len(t, conf.ApikeyRouteTableBindings[apiKey], 3)
}

func TestAIRouteExporter_AIRouteGenerator_NoGlobal(t *testing.T) {
	setupState()
	ctx := context.Background()

	apiKey := "ak-key-1"
	apiKeyStore := &fakeAPIKeyStorager{
		fetchListFn: func(ctx context.Context, filter *api_key.APIKeyFilter) ([]*api_key.APIKeyParam, error) {
			return []*api_key.APIKeyParam{
				{
					ID:  lib.PString("key-1"),
					Key: &apiKey,
				},
			}, nil
		},
	}

	entityStore := &fakeEntityStorager{
		listFn: func(ctx context.Context, filter *entity.EntityFilter) ([]*entity.EntityParam, error) {
			return nil, nil
		},
	}

	routeRulesStore := &fakeRouteRulesStorager{
		fetchFn: func(ctx context.Context, ruleType string, owner *string) (*shared.RouteRulesParam, error) {
			return nil, nil
		},
	}

	e := NewAIRouteExporter(
		apiKeyStore,
		entityStore,
		routeRulesStore,
		newTestTargetAffinityManager(),
		iversion_control.NewVersionControllerManager(&fakeTxn{}, &fakeVersionControlStorager{}),
	)

	data, err := e.AIRouteGenerator(ctx)
	require.NoError(t, err)
	conf := data.DataWithoutVersion.(*AiRouteDataExport)
	assert.Empty(t, conf.RouteRules)
	assert.Empty(t, conf.ApikeyRouteTableBindings)
}

func TestAIRouteExporter_AIRouteGenerator_FetchEntitiesError(t *testing.T) {
	setupState()
	ctx := context.Background()

	entityStore := &fakeEntityStorager{
		listFn: func(ctx context.Context, filter *entity.EntityFilter) ([]*entity.EntityParam, error) {
			return nil, errors.New("entity fetch failed")
		},
	}

	e := newTestAIRouteExporter()
	e.entityStorager = entityStore

	data, err := e.AIRouteGenerator(ctx)
	require.Error(t, err)
	assert.Nil(t, data)
}

func TestConvertToRouteTableExport(t *testing.T) {
	name := "rule-1"
	cond := "default_t()"
	cluster := "cluster-1"
	model := "gpt-4"
	weight := 100
	fallbackCluster := "cluster-2"
	fallbackModel := "gpt-3.5"

	param := &shared.RouteRulesParam{
		Enabled: lib.PBool(true),
		Rules: []*shared.AiRouteRuleParam{
			{
				Name: &name,
				Cond: &cond,
				Targets: []*shared.AiRouteTargetParam{
					{
						ClusterName: &cluster,
						Model:       &model,
						Weight:      &weight,
					},
				},
				Fallbacks: []*shared.AiRouteFallbackParam{
					{
						ClusterName: &fallbackCluster,
						Model:       &fallbackModel,
					},
				},
			},
		},
	}

	export := convertToRouteTableExport(shared.RouteRulesTypeAPIKey, "owner-1", param.Rules)
	assert.Equal(t, shared.RouteRulesTypeAPIKey, export.Type)
	assert.Equal(t, "owner-1", export.Owner)
	require.Len(t, export.Rules, 1)
	assert.Equal(t, "rule-1", export.Rules[0].Name)
	assert.Equal(t, "default_t()", export.Rules[0].Cond)
	require.Len(t, export.Rules[0].Targets, 1)
	assert.Equal(t, "cluster-1", export.Rules[0].Targets[0].ClusterName)
	assert.Equal(t, "gpt-4", export.Rules[0].Targets[0].Model)
	assert.Equal(t, 100, export.Rules[0].Targets[0].Weight)
	require.Len(t, export.Rules[0].Fallbacks, 1)
	assert.Equal(t, "cluster-2", export.Rules[0].Fallbacks[0].ClusterName)
	assert.Equal(t, "gpt-3.5", export.Rules[0].Fallbacks[0].Model)
}

func TestConvertToRouteTableExport_NilPointers(t *testing.T) {
	param := &shared.RouteRulesParam{
		Rules: []*shared.AiRouteRuleParam{
			{},
		},
	}

	export := convertToRouteTableExport(shared.RouteRulesTypeGlobal, "global", param.Rules)
	require.Len(t, export.Rules, 1)
	assert.Empty(t, export.Rules[0].Name)
	assert.Empty(t, export.Rules[0].Cond)
	assert.Empty(t, export.Rules[0].Targets)
	assert.Empty(t, export.Rules[0].Fallbacks)
}

func TestAIRouteExporter_AIRouteGenerator_TargetAffinity(t *testing.T) {
	setupState()
	ctx := context.Background()

	apiKey := "ak-key-1"
	apiKeyStore := &fakeAPIKeyStorager{
		fetchListFn: func(ctx context.Context, filter *api_key.APIKeyFilter) ([]*api_key.APIKeyParam, error) {
			return []*api_key.APIKeyParam{{ID: lib.PString("key-1"), Key: &apiKey}}, nil
		},
	}
	entityStore := &fakeEntityStorager{
		listFn: func(ctx context.Context, filter *entity.EntityFilter) ([]*entity.EntityParam, error) {
			return nil, nil
		},
	}
	routeRulesStore := &fakeRouteRulesStorager{
		fetchFn: func(ctx context.Context, ruleType string, owner *string) (*shared.RouteRulesParam, error) {
			return nil, nil
		},
	}

	build := func(affStore target_affinity.TargetAffinityStorager) *AiRouteDataExport {
		e := NewAIRouteExporter(
			apiKeyStore,
			entityStore,
			routeRulesStore,
			target_affinity.NewTargetAffinityManager(&fakeTxn{}, affStore),
			iversion_control.NewVersionControllerManager(&fakeTxn{}, &fakeVersionControlStorager{}),
		)
		data, err := e.AIRouteGenerator(ctx)
		require.NoError(t, err)
		return data.DataWithoutVersion.(*AiRouteDataExport)
	}

	t.Run("empty settings table exports documented defaults", func(t *testing.T) {
		conf := build(&fakeTargetAffinityStorager{})
		require.NotNil(t, conf.TargetAffinity)
		assert.False(t, conf.TargetAffinity.Enabled)
		assert.Equal(t, target_affinity.DefaultSessionKeyType, conf.TargetAffinity.SessionKeyType)
		assert.Equal(t, target_affinity.DefaultSessionKeyFallback, conf.TargetAffinity.SessionKeyFallback)
		assert.Equal(t, target_affinity.DefaultBindingTTLSeconds, conf.TargetAffinity.BindingTTLSeconds)
		assert.True(t, conf.TargetAffinity.FailoverReselect)
	})

	t.Run("saved config exported verbatim", func(t *testing.T) {
		cfg := `{"enabled":true,"session_key":{"type":"header","header_name":"X-Session-Id","fallback":"api_key"},"binding_ttl_seconds":300,"failover_reselect":false}`
		store := &fakeTargetAffinityStorager{row: &target_affinity.Row{Config: &cfg}}
		conf := build(store)
		require.NotNil(t, conf.TargetAffinity)
		assert.True(t, conf.TargetAffinity.Enabled)
		assert.Equal(t, "header", conf.TargetAffinity.SessionKeyType)
		assert.Equal(t, "X-Session-Id", conf.TargetAffinity.SessionKeyHeader)
		assert.Equal(t, "api_key", conf.TargetAffinity.SessionKeyFallback)
		assert.Equal(t, 300, conf.TargetAffinity.BindingTTLSeconds)
		assert.False(t, conf.TargetAffinity.FailoverReselect)
	})
}

func TestAIRouteExporter_AIRouteGenerator_BatchPreloadDeduplicatesLookups(t *testing.T) {
	setupState()
	ctx := context.Background()

	keyRuleID, otherRuleID := int64(11), int64(12)
	parentRuleID, childRuleID := int64(21), int64(22)
	parentEntityID, childEntityID := "e-parent", "e-child"

	apiKeyStore := &fakeAPIKeyStorager{
		fetchListFn: func(ctx context.Context, filter *api_key.APIKeyFilter) ([]*api_key.APIKeyParam, error) {
			return []*api_key.APIKeyParam{
				{Key: lib.PString("ak-1"), EntityID: &childEntityID, RouteRulesID: &keyRuleID},
				{Key: lib.PString("ak-2"), EntityID: &childEntityID, RouteRulesID: &keyRuleID},
				{Key: nil, EntityID: &childEntityID, RouteRulesID: &otherRuleID},
			}, nil
		},
	}
	entityStore := &fakeEntityStorager{
		listFn: func(ctx context.Context, filter *entity.EntityFilter) ([]*entity.EntityParam, error) {
			return []*entity.EntityParam{
				{EntityID: &childEntityID, Name: lib.PString("child-team"), ParentID: &parentEntityID, RouteRulesID: &childRuleID},
				{EntityID: &parentEntityID, Name: lib.PString("parent-team"), RouteRulesID: &parentRuleID},
			}, nil
		},
	}

	newRuleParam := func(id int64, name, model string) *shared.RouteRulesParam {
		return &shared.RouteRulesParam{
			ID:      &id,
			Enabled: lib.PBool(true),
			Rules: []*shared.AiRouteRuleParam{{
				Name:    &name,
				Cond:    lib.PString("default_t()"),
				Targets: []*shared.AiRouteTargetParam{{ClusterName: lib.PString("c-" + model), Model: &model, Weight: lib.PInt(100)}},
			}},
		}
	}
	routeRulesStore := &fakeRouteRulesStorager{
		fetchFn: func(ctx context.Context, ruleType string, owner *string) (*shared.RouteRulesParam, error) {
			return &shared.RouteRulesParam{Enabled: lib.PBool(true), Rules: []*shared.AiRouteRuleParam{}}, nil
		},
		allFn: func(ctx context.Context) ([]*shared.RouteRulesParam, error) {
			return []*shared.RouteRulesParam{
				newRuleParam(keyRuleID, "key-rule", "m-key"),
				newRuleParam(otherRuleID, "unused-key-rule", "m-unused"),
				newRuleParam(parentRuleID, "parent-rule", "m-parent"),
				newRuleParam(childRuleID, "child-rule", "m-child"),
			}, nil
		},
		fetchByIDFn: func(ctx context.Context, id int64) (*shared.RouteRulesParam, error) {
			t.Errorf("unexpected FetchRouteRulesByID(%d)", id)
			return nil, errors.New("unexpected single fetch")
		},
	}

	e := NewAIRouteExporter(
		apiKeyStore,
		entityStore,
		routeRulesStore,
		newTestTargetAffinityManager(),
		iversion_control.NewVersionControllerManager(&fakeTxn{}, &fakeVersionControlStorager{}),
	)
	data, err := e.AIRouteGenerator(ctx)
	require.NoError(t, err)
	conf := data.DataWithoutVersion.(*AiRouteDataExport)

	assert.Empty(t, routeRulesStore.fetchedByID)
	assert.Equal(t, 1, routeRulesStore.fetchedAll)
	require.Len(t, routeRulesStore.fetched, 1)
	assert.Equal(t, shared.RouteRulesTypeGlobal, routeRulesStore.fetched[0].ruleType)

	require.Len(t, conf.RouteRules, 5)
	for _, key := range []string{"apikey_ak-1", "apikey_ak-2", "entity_child-team", "entity_parent-team", "global_default"} {
		assert.Contains(t, conf.RouteRules, key)
	}
	require.Len(t, conf.RouteRules["apikey_ak-1"].Rules, 1)
	assert.Equal(t, "key-rule", conf.RouteRules["apikey_ak-1"].Rules[0].Name)
	assert.Equal(t, "m-key", conf.RouteRules["apikey_ak-1"].Rules[0].Targets[0].Model)
	require.Len(t, conf.RouteRules["entity_child-team"].Rules, 1)
	assert.Equal(t, "child-rule", conf.RouteRules["entity_child-team"].Rules[0].Name)
	require.Len(t, conf.RouteRules["entity_parent-team"].Rules, 1)
	assert.Equal(t, "parent-rule", conf.RouteRules["entity_parent-team"].Rules[0].Name)

	require.Len(t, conf.ApikeyRouteTableBindings, 2)
	wantBinding := []string{"apikey_ak-1", "entity_child-team", "entity_parent-team", "global_default"}
	assert.Equal(t, wantBinding, conf.ApikeyRouteTableBindings["ak-1"])
	assert.Equal(t, []string{"apikey_ak-2", "entity_child-team", "entity_parent-team", "global_default"}, conf.ApikeyRouteTableBindings["ak-2"])
}

func TestAIRouteExporter_AIRouteGenerator_MissingAndInvalidRuleRefs(t *testing.T) {
	setupState()
	ctx := context.Background()

	danglingKeyID, danglingEntityID := int64(888), int64(999)
	parentRuleID, validEntityRuleID, disabledRuleID, nilEnabledRuleID := int64(31), int64(32), int64(33), int64(34)
	e1, e2, e4, e5 := "e1", "e2", "e4", "e5"

	apiKeyStore := &fakeAPIKeyStorager{
		fetchListFn: func(ctx context.Context, filter *api_key.APIKeyFilter) ([]*api_key.APIKeyParam, error) {
			return []*api_key.APIKeyParam{
				{Key: lib.PString("ak-dangling"), RouteRulesID: &danglingKeyID, EntityID: &e1},
				{Key: lib.PString("ak-valid-key-rule"), RouteRulesID: &validEntityRuleID, EntityID: &e4},
				{Key: lib.PString("ak-disabled"), RouteRulesID: &disabledRuleID, EntityID: &e5},
			}, nil
		},
	}
	entityStore := &fakeEntityStorager{
		listFn: func(ctx context.Context, filter *entity.EntityFilter) ([]*entity.EntityParam, error) {
			return []*entity.EntityParam{
				{EntityID: &e1, Name: lib.PString("team-dangling"), ParentID: &e2, RouteRulesID: &danglingEntityID},
				{EntityID: &e2, Name: lib.PString("parent-valid"), RouteRulesID: &parentRuleID},
				{EntityID: &e4, Name: nil, RouteRulesID: &validEntityRuleID},
				{EntityID: &e5, Name: lib.PString("team-nil-enabled"), RouteRulesID: &nilEnabledRuleID},
			}, nil
		},
	}

	routeRulesStore := &fakeRouteRulesStorager{
		fetchFn: func(ctx context.Context, ruleType string, owner *string) (*shared.RouteRulesParam, error) {
			return nil, nil
		},
		allFn: func(ctx context.Context) ([]*shared.RouteRulesParam, error) {
			return []*shared.RouteRulesParam{
				nil,
				{ID: nil, Enabled: lib.PBool(true), Rules: []*shared.AiRouteRuleParam{{Name: lib.PString("nil-id-rule")}}},
				{ID: &parentRuleID, Enabled: lib.PBool(true), Rules: []*shared.AiRouteRuleParam{{Name: lib.PString("parent-rule")}}},
				{ID: &validEntityRuleID, Enabled: lib.PBool(true), Rules: []*shared.AiRouteRuleParam{{Name: lib.PString("shared-rule-32")}}},
				{ID: &disabledRuleID, Enabled: lib.PBool(false), Rules: []*shared.AiRouteRuleParam{{Name: lib.PString("disabled-rule")}}},
				{ID: &nilEnabledRuleID, Enabled: nil, Rules: []*shared.AiRouteRuleParam{{Name: lib.PString("nil-enabled-rule")}}},
			}, nil
		},
	}

	e := NewAIRouteExporter(
		apiKeyStore,
		entityStore,
		routeRulesStore,
		newTestTargetAffinityManager(),
		iversion_control.NewVersionControllerManager(&fakeTxn{}, &fakeVersionControlStorager{}),
	)
	data, err := e.AIRouteGenerator(ctx)
	require.NoError(t, err)
	conf := data.DataWithoutVersion.(*AiRouteDataExport)

	assert.Empty(t, routeRulesStore.fetchedByID)
	assert.Equal(t, 1, routeRulesStore.fetchedAll)

	require.Len(t, conf.RouteRules, 2)
	assert.Contains(t, conf.RouteRules, "entity_parent-valid")
	require.Contains(t, conf.RouteRules, "apikey_ak-valid-key-rule")
	require.Len(t, conf.RouteRules["apikey_ak-valid-key-rule"].Rules, 1)
	assert.Equal(t, "shared-rule-32", conf.RouteRules["apikey_ak-valid-key-rule"].Rules[0].Name)

	require.Len(t, conf.ApikeyRouteTableBindings, 2)
	assert.Equal(t, []string{"entity_parent-valid"}, conf.ApikeyRouteTableBindings["ak-dangling"])
	assert.Equal(t, []string{"apikey_ak-valid-key-rule"}, conf.ApikeyRouteTableBindings["ak-valid-key-rule"])
	assert.NotContains(t, conf.ApikeyRouteTableBindings, "ak-disabled")
}

func TestAIRouteExporter_AIRouteGenerator_FetchAllRouteRulesError(t *testing.T) {
	setupState()
	ctx := context.Background()

	versionStore := &fakeVersionControlStorager{}
	routeRulesStore := &fakeRouteRulesStorager{
		allFn: func(ctx context.Context) ([]*shared.RouteRulesParam, error) {
			return nil, errors.New("route rules batch failed")
		},
	}
	e := NewAIRouteExporter(
		&fakeAPIKeyStorager{},
		&fakeEntityStorager{},
		routeRulesStore,
		newTestTargetAffinityManager(),
		iversion_control.NewVersionControllerManager(&fakeTxn{}, versionStore),
	)

	data, err := e.AIRouteGenerator(ctx)
	require.Error(t, err)
	assert.Nil(t, data)
	assert.Contains(t, err.Error(), "fetch all route rules error")
	assert.Contains(t, err.Error(), "route rules batch failed")

	conf, err := e.ConfigExport(ctx, "")
	require.Error(t, err)
	assert.Nil(t, conf)
	assert.Contains(t, err.Error(), "fetch all route rules error")
	assert.Empty(t, versionStore.upserted)
	assert.Equal(t, 2, routeRulesStore.fetchedAll)
}

func TestAIRouteExporter_AIRouteGenerator_NoRefsSinglePreload(t *testing.T) {
	setupState()
	ctx := context.Background()

	apiKeyStore := &fakeAPIKeyStorager{
		fetchListFn: func(ctx context.Context, filter *api_key.APIKeyFilter) ([]*api_key.APIKeyParam, error) {
			return []*api_key.APIKeyParam{{Key: lib.PString("ak-1")}, {Key: lib.PString("ak-2")}}, nil
		},
	}
	routeRulesStore := &fakeRouteRulesStorager{
		fetchFn: func(ctx context.Context, ruleType string, owner *string) (*shared.RouteRulesParam, error) {
			return &shared.RouteRulesParam{Enabled: lib.PBool(false)}, nil
		},
		allFn: func(ctx context.Context) ([]*shared.RouteRulesParam, error) {
			return []*shared.RouteRulesParam{}, nil
		},
	}
	e := NewAIRouteExporter(
		apiKeyStore,
		&fakeEntityStorager{},
		routeRulesStore,
		newTestTargetAffinityManager(),
		iversion_control.NewVersionControllerManager(&fakeTxn{}, &fakeVersionControlStorager{}),
	)
	data, err := e.AIRouteGenerator(ctx)
	require.NoError(t, err)
	conf := data.DataWithoutVersion.(*AiRouteDataExport)

	assert.Empty(t, routeRulesStore.fetchedByID)
	assert.Equal(t, 1, routeRulesStore.fetchedAll)
	assert.Empty(t, conf.RouteRules)
	assert.Empty(t, conf.ApikeyRouteTableBindings)
	assert.NotNil(t, conf.TargetAffinity)
}
