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

package api_key_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rainway-ai-gateway/ai-gateway-api/model/api_key"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/entity"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/quota"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/rate_limit_policy"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/shared"
	routeRulesStorage "github.com/rainway-ai-gateway/ai-gateway-api/storage/rdb/route_rules"
)

// Compile-time checks: production adapters and route rules storager satisfy the
// narrow batch interfaces used inside model/api_key (issue #337).
var _ interface {
	FetchRouteRulesByIDs(ctx context.Context, ids []int64) (map[int64]*shared.RouteRulesParam, error)
} = (*routeRulesStorage.RouteRulesStorager)(nil)

type wiringTxn struct{}

func (wiringTxn) AtomExecute(ctx context.Context, do func(context.Context) error) error {
	return do(ctx)
}

type wiringKeyStore struct {
	api_key.APIKeyStorager
	list []*api_key.APIKeyParam
}

func (w *wiringKeyStore) FetchAPIKeyList(ctx context.Context, filter *api_key.APIKeyFilter) ([]*api_key.APIKeyParam, error) {
	return w.list, nil
}

type wiringQPStore struct {
	quota.QuotaPlanStorager
	singleCalls int
	listCalls   int
	gotFilter   *quota.QuotaPlanFilter
}

func (w *wiringQPStore) FetchQuotaPlan(ctx context.Context, filter *quota.QuotaPlanFilter) (*quota.QuotaPlanParam, error) {
	w.singleCalls++
	return nil, nil
}

func (w *wiringQPStore) FetchQuotaPlanList(ctx context.Context, filter *quota.QuotaPlanFilter) ([]*quota.QuotaPlanParam, error) {
	w.listCalls++
	w.gotFilter = filter
	id := int64(11)
	return []*quota.QuotaPlanParam{{ID: &id, Quota: sharedFloat(88), Unlimited: sharedBool(false)}}, nil
}

type wiringRLStore struct {
	rate_limit_policy.RateLimitPolicyStorager
	singleCalls int
	listCalls   int
}

func (w *wiringRLStore) FetchRateLimitPolicy(ctx context.Context, filter *rate_limit_policy.RateLimitPolicyFilter) (*rate_limit_policy.RateLimitPolicyParam, error) {
	w.singleCalls++
	return nil, nil
}

func (w *wiringRLStore) FetchRateLimitPolicyList(ctx context.Context, filter *rate_limit_policy.RateLimitPolicyFilter) ([]*rate_limit_policy.RateLimitPolicyParam, error) {
	w.listCalls++
	id := int64(22)
	enabled := true
	return []*rate_limit_policy.RateLimitPolicyParam{{ID: &id, Enabled: &enabled}}, nil
}

type wiringEntityStore struct {
	entity.EntityStorager
	singleCalls int
	listCalls   int
}

func (w *wiringEntityStore) FetchEntity(ctx context.Context, filter *entity.EntityFilter) (*entity.EntityParam, error) {
	w.singleCalls++
	return nil, nil
}

func (w *wiringEntityStore) FetchEntityList(ctx context.Context, filter *entity.EntityFilter) ([]*entity.EntityParam, error) {
	w.listCalls++
	if len(filter.EntityIDs) != 1 || filter.EntityIDs[0] != "ent-1" {
		return nil, nil
	}
	entID := "ent-1"
	name := "entity-one"
	return []*entity.EntityParam{{EntityID: &entID, Name: &name}}, nil
}

func sharedFloat(v float64) *float64 { return &v }
func sharedBool(v bool) *bool        { return &v }

func TestAPIKeyListProductionAdaptersUseBatch(t *testing.T) {
	ctx := context.Background()
	planID := int64(11)
	policyID := int64(22)
	entID := "ent-1"
	keyVal := "ak-value"
	enabled := true

	keyStore := &wiringKeyStore{
		list: []*api_key.APIKeyParam{{
			Key:               &keyVal,
			Enable:            &enabled,
			QuotaPlanID:       &planID,
			RateLimitPolicyID: &policyID,
			EntityID:          &entID,
		}},
	}
	qpInner := &wiringQPStore{}
	rlInner := &wiringRLStore{}
	entInner := &wiringEntityStore{}
	qpAdapter := quota.NewQuotaPlanStoragerAdapter(qpInner)
	rlAdapter := rate_limit_policy.NewRateLimitPolicyStoragerAdapter(rlInner)
	entAdapter := entity.NewEntityStoragerAdapter(entInner)

	// 构造函数静态返回 shared 接口，运行时动态类型必须满足批量窄接口。
	_, okQP := any(qpAdapter).(interface {
		FetchQuotaPlansByIDs(ctx context.Context, ids []int64) (map[int64]*shared.QuotaPlanParam, error)
	})
	_, okRL := any(rlAdapter).(interface {
		FetchRateLimitPoliciesByIDs(ctx context.Context, ids []int64) (map[int64]*shared.RateLimitPolicyParam, error)
	})
	_, okEnt := any(entAdapter).(interface {
		FetchEntitiesByIDs(ctx context.Context, ids []string) (map[string]*shared.EntitySummary, error)
	})
	require.True(t, okQP && okRL && okEnt, "production adapters must implement batch methods")

	m := api_key.NewAPIKeyManager(
		wiringTxn{},
		keyStore,
		qpAdapter,
		rlAdapter,
		routeRulesStorage.NewRouteRulesStorager(nil),
		entAdapter,
		nil,
	)

	got, err := m.FetchAPIKeyList(ctx, &api_key.APIKeyFilter{Page: sharedInt(1), PageSize: sharedInt(20)})
	require.NoError(t, err)
	require.Len(t, got, 1)

	assert.Equal(t, 0, qpInner.singleCalls)
	assert.Equal(t, 1, qpInner.listCalls)
	require.NotNil(t, qpInner.gotFilter)
	assert.Equal(t, []int64{11}, qpInner.gotFilter.IDs)

	assert.Equal(t, 0, rlInner.singleCalls)
	assert.Equal(t, 1, rlInner.listCalls)

	assert.Equal(t, 0, entInner.singleCalls)
	assert.Equal(t, 1, entInner.listCalls)

	assert.Equal(t, float64(88), *got[0].QuotaPlan.Quota)
	assert.NotNil(t, got[0].RateLimitPolicy.Enabled)
	assert.True(t, *got[0].RateLimitPolicy.Enabled)
	require.NotNil(t, got[0].Entity)
	assert.Equal(t, "entity-one", *got[0].Entity.Name)
}

func sharedInt(v int) *int { return &v }
