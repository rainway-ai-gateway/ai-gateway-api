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

package api_key

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rainway-ai-gateway/ai-gateway-api/model/shared"
)

func ptrInt(i int) *int { return &i }

type batchQuotaPlanStore struct {
	*fakeQuotaPlanStorager
	byIDsFn     func(ctx context.Context, ids []int64) (map[int64]*shared.QuotaPlanParam, error)
	batchCalls  int
	gotIDs      [][]int64
	singleCalls int
}

func (b *batchQuotaPlanStore) FetchQuotaPlansByIDs(ctx context.Context, ids []int64) (map[int64]*shared.QuotaPlanParam, error) {
	b.batchCalls++
	b.gotIDs = append(b.gotIDs, append([]int64(nil), ids...))
	if b.byIDsFn != nil {
		return b.byIDsFn(ctx, ids)
	}
	return map[int64]*shared.QuotaPlanParam{}, nil
}

func (b *batchQuotaPlanStore) FetchQuotaPlan(ctx context.Context, id int64) (*shared.QuotaPlanParam, error) {
	b.singleCalls++
	return b.fakeQuotaPlanStorager.FetchQuotaPlan(ctx, id)
}

type batchRateLimitStore struct {
	*fakeRateLimitPolicyStorager
	byIDsFn     func(ctx context.Context, ids []int64) (map[int64]*shared.RateLimitPolicyParam, error)
	batchCalls  int
	gotIDs      [][]int64
	singleCalls int
}

func (b *batchRateLimitStore) FetchRateLimitPoliciesByIDs(ctx context.Context, ids []int64) (map[int64]*shared.RateLimitPolicyParam, error) {
	b.batchCalls++
	b.gotIDs = append(b.gotIDs, append([]int64(nil), ids...))
	if b.byIDsFn != nil {
		return b.byIDsFn(ctx, ids)
	}
	return map[int64]*shared.RateLimitPolicyParam{}, nil
}

func (b *batchRateLimitStore) FetchRateLimitPolicy(ctx context.Context, id int64) (*shared.RateLimitPolicyParam, error) {
	b.singleCalls++
	return b.fakeRateLimitPolicyStorager.FetchRateLimitPolicy(ctx, id)
}

type batchRouteRulesStore struct {
	*fakeRouteRulesStorager
	byIDsFn     func(ctx context.Context, ids []int64) (map[int64]*shared.RouteRulesParam, error)
	batchCalls  int
	singleCalls int
}

func (b *batchRouteRulesStore) FetchRouteRulesByIDs(ctx context.Context, ids []int64) (map[int64]*shared.RouteRulesParam, error) {
	b.batchCalls++
	if b.byIDsFn != nil {
		return b.byIDsFn(ctx, ids)
	}
	return map[int64]*shared.RouteRulesParam{}, nil
}

func (b *batchRouteRulesStore) FetchRouteRulesByID(ctx context.Context, id int64) (*shared.RouteRulesParam, error) {
	b.singleCalls++
	return b.fakeRouteRulesStorager.FetchRouteRulesByID(ctx, id)
}

type batchEntityStore struct {
	*fakeEntityStorager
	byIDsFn     func(ctx context.Context, ids []string) (map[string]*shared.EntitySummary, error)
	batchCalls  int
	singleCalls int
}

func (b *batchEntityStore) FetchEntitiesByIDs(ctx context.Context, ids []string) (map[string]*shared.EntitySummary, error) {
	b.batchCalls++
	if b.byIDsFn != nil {
		return b.byIDsFn(ctx, ids)
	}
	return map[string]*shared.EntitySummary{}, nil
}

func (b *batchEntityStore) FetchEntity(ctx context.Context, filter *shared.EntityFilter) (*shared.EntitySummary, error) {
	b.singleCalls++
	return b.fakeEntityStorager.FetchEntity(ctx, filter)
}

func TestFetchAPIKeyList_BatchPopulateConstantQueries(t *testing.T) {
	ctx := context.Background()
	plans := map[int64]*shared.QuotaPlanParam{
		1: {Quota: ptrFloat64(100), Unit: ptrString("total_token")},
		2: {Quota: ptrFloat64(200), Unit: ptrString("total_token")},
		3: {Quota: ptrFloat64(300), Unit: ptrString("total_token")},
		4: {Quota: ptrFloat64(400), Unit: ptrString("total_token")},
		5: {Quota: ptrFloat64(500), Unit: ptrString("total_token")},
	}
	policies := map[int64]*shared.RateLimitPolicyParam{
		10: {Enabled: ptrBool(true)}, 11: {Enabled: ptrBool(true)}, 12: {Enabled: ptrBool(false)},
		13: {Enabled: ptrBool(true)}, 14: {Enabled: ptrBool(true)},
	}
	rules := map[int64]*shared.RouteRulesParam{
		20: {Enabled: ptrBool(true)}, 21: {Enabled: ptrBool(true)}, 22: {Enabled: ptrBool(true)},
		23: {Enabled: ptrBool(true)}, 24: {Enabled: ptrBool(true)},
	}
	entities := map[string]*shared.EntitySummary{
		"e1": {ID: ptrString("e1"), Name: ptrString("name-e1")},
		"e2": {ID: ptrString("e2"), Name: ptrString("name-e2")},
		"e3": {ID: ptrString("e3"), Name: ptrString("name-e3")},
		"e4": {ID: ptrString("e4"), Name: ptrString("name-e4")},
		"e5": {ID: ptrString("e5"), Name: ptrString("name-e5")},
	}

	var page []*APIKeyParam
	for i := 0; i < 30; i++ {
		k := ptrString("key-" + string(rune('a'+i%26)) + string(rune('0'+i%10)))
		item := &APIKeyParam{Key: k}
		if i < 25 {
			item.QuotaPlanID = ptrInt64(int64(i%5 + 1))
			item.RateLimitPolicyID = ptrInt64(int64(i%5 + 10))
			item.RouteRulesID = ptrInt64(int64(i%5 + 20))
			entID := []string{"e1", "e2", "e3", "e4", "e5"}[i%5]
			item.EntityID = &entID
		} else if i == 26 {
			// 外键指向已不存在的关联行：保留默认占位对象且不报错。
			item.QuotaPlanID = ptrInt64(999)
			item.RateLimitPolicyID = ptrInt64(999)
			item.RouteRulesID = ptrInt64(999)
			missingEnt := "missing-ent"
			item.EntityID = &missingEnt
		}
		page = append(page, item)
	}

	keyStore := &fakeAPIKeyStorager{
		fetchAPIKeyListFn: func(ctx context.Context, filter *APIKeyFilter) ([]*APIKeyParam, error) {
			return page, nil
		},
	}
	qp := &batchQuotaPlanStore{
		fakeQuotaPlanStorager: &fakeQuotaPlanStorager{},
		byIDsFn: func(ctx context.Context, ids []int64) (map[int64]*shared.QuotaPlanParam, error) {
			rst := map[int64]*shared.QuotaPlanParam{}
			for _, id := range ids {
				if p, ok := plans[id]; ok {
					rst[id] = p
				}
			}
			return rst, nil
		},
	}
	rl := &batchRateLimitStore{
		fakeRateLimitPolicyStorager: &fakeRateLimitPolicyStorager{},
		byIDsFn: func(ctx context.Context, ids []int64) (map[int64]*shared.RateLimitPolicyParam, error) {
			rst := map[int64]*shared.RateLimitPolicyParam{}
			for _, id := range ids {
				if p, ok := policies[id]; ok {
					rst[id] = p
				}
			}
			return rst, nil
		},
	}
	rr := &batchRouteRulesStore{
		fakeRouteRulesStorager: &fakeRouteRulesStorager{},
		byIDsFn: func(ctx context.Context, ids []int64) (map[int64]*shared.RouteRulesParam, error) {
			rst := map[int64]*shared.RouteRulesParam{}
			for _, id := range ids {
				if p, ok := rules[id]; ok {
					rst[id] = p
				}
			}
			return rst, nil
		},
	}
	ent := &batchEntityStore{
		fakeEntityStorager: &fakeEntityStorager{},
		byIDsFn: func(ctx context.Context, ids []string) (map[string]*shared.EntitySummary, error) {
			rst := map[string]*shared.EntitySummary{}
			for _, id := range ids {
				if e, ok := entities[id]; ok {
					rst[id] = e
				}
			}
			return rst, nil
		},
	}
	cache := &fakeQuotaCache{
		batchGetRemainingFn: func(ctx context.Context, keys []string, unit *string) (map[string]float64, error) {
			rst := make(map[string]float64, len(keys))
			for _, k := range keys {
				rst[k] = 50
			}
			return rst, nil
		},
	}

	m := NewAPIKeyManager(&fakeTxn{}, keyStore, qp, rl, rr, ent, cache)
	got, err := m.FetchAPIKeyList(ctx, &APIKeyFilter{})
	require.NoError(t, err)
	require.Len(t, got, 30)

	// 每类关联最多 1 次批量调用，单查 0 次；ID 已去重（5 个有效 + 1 个悬空 ID = 6 个唯一值）。
	assert.Equal(t, 1, qp.batchCalls)
	assert.Equal(t, 0, qp.singleCalls)
	require.Len(t, qp.gotIDs, 1)
	assert.Len(t, qp.gotIDs[0], 6)
	assert.Equal(t, 1, rl.batchCalls)
	assert.Equal(t, 0, rl.singleCalls)
	assert.Equal(t, 1, rr.batchCalls)
	assert.Equal(t, 0, rr.singleCalls)
	assert.Equal(t, 1, ent.batchCalls)
	assert.Equal(t, 0, ent.singleCalls)

	// 第 1 个 key：关联填充且余额来自批量缓存。
	assert.Equal(t, float64(100), *got[0].QuotaPlan.Quota)
	require.NotNil(t, got[0].QuotaPlan.Balance)
	assert.Equal(t, float64(50), *got[0].QuotaPlan.Balance.Remaining)
	assert.Equal(t, true, *got[0].RateLimitPolicy.Enabled)
	assert.Equal(t, "name-e1", *got[0].Entity.Name)

	// 第 26 个 key（i=25）：无外键时保留默认占位结构。
	assert.NotNil(t, got[25].QuotaPlan)
	assert.Nil(t, got[25].QuotaPlan.Quota)
	assert.NotNil(t, got[25].RouteRules.Enabled)
	assert.False(t, *got[25].RouteRules.Enabled)
	assert.NotNil(t, got[25].RouteRules.Rules)
	assert.Empty(t, got[25].RouteRules.Rules)

	// 第 27 个 key（i=26）：外键悬空时保留默认占位结构，Entity 为 nil。
	assert.NotNil(t, got[26].QuotaPlan)
	assert.Nil(t, got[26].QuotaPlan.Quota)
	assert.NotNil(t, got[26].RouteRules)
	assert.Equal(t, 999, int(*got[26].QuotaPlanID))
	assert.Nil(t, got[26].Entity)
}

func TestFetchAPIKeyList_BatchSharedQuotaPlanBalanceIsolation(t *testing.T) {
	ctx := context.Background()
	sharedPlanID := int64(7)
	keyStore := &fakeAPIKeyStorager{
		fetchAPIKeyListFn: func(ctx context.Context, filter *APIKeyFilter) ([]*APIKeyParam, error) {
			return []*APIKeyParam{
				{Key: ptrString("ak-key-1"), QuotaPlanID: &sharedPlanID},
				{Key: ptrString("ak-key-2"), QuotaPlanID: &sharedPlanID},
			}, nil
		},
	}
	qp := &batchQuotaPlanStore{
		fakeQuotaPlanStorager: &fakeQuotaPlanStorager{},
		byIDsFn: func(ctx context.Context, ids []int64) (map[int64]*shared.QuotaPlanParam, error) {
			return map[int64]*shared.QuotaPlanParam{
				7: {Quota: ptrFloat64(100), Unit: ptrString("total_token"), Unlimited: ptrBool(false)},
			}, nil
		},
	}
	cache := &fakeQuotaCache{
		batchGetRemainingFn: func(ctx context.Context, keys []string, unit *string) (map[string]float64, error) {
			return map[string]float64{"ak-key-1": 80, "ak-key-2": 30}, nil
		},
	}
	m := NewAPIKeyManager(&fakeTxn{}, keyStore, qp, nil, nil, nil, cache)
	got, err := m.FetchAPIKeyList(ctx, &APIKeyFilter{})
	require.NoError(t, err)
	require.Len(t, got, 2)

	assert.NotSame(t, got[0].QuotaPlan, got[1].QuotaPlan)
	assert.Equal(t, float64(80), *got[0].QuotaPlan.Balance.Remaining)
	assert.Equal(t, float64(20), *got[0].QuotaPlan.Balance.Used)
	assert.Equal(t, float64(30), *got[1].QuotaPlan.Balance.Remaining)
	assert.Equal(t, float64(70), *got[1].QuotaPlan.Balance.Used)
}

func TestFetchAPIKeyList_BatchChunkingAndEmpty(t *testing.T) {
	ctx := context.Background()
	const total = 1200
	keys := make([]*APIKeyParam, 0, total)
	for i := 0; i < total; i++ {
		keys = append(keys, &APIKeyParam{Key: ptrString("k"), QuotaPlanID: ptrInt64(int64(i + 1))})
	}
	keyStore := &fakeAPIKeyStorager{
		fetchAPIKeyListFn: func(ctx context.Context, filter *APIKeyFilter) ([]*APIKeyParam, error) {
			return keys, nil
		},
	}
	qp := &batchQuotaPlanStore{
		fakeQuotaPlanStorager: &fakeQuotaPlanStorager{},
		byIDsFn: func(ctx context.Context, ids []int64) (map[int64]*shared.QuotaPlanParam, error) {
			rst := make(map[int64]*shared.QuotaPlanParam, len(ids))
			for _, id := range ids {
				rst[id] = &shared.QuotaPlanParam{Quota: ptrFloat64(float64(id))}
			}
			return rst, nil
		},
	}
	m := NewAPIKeyManager(&fakeTxn{}, keyStore, qp, nil, nil, nil, nil)
	got, err := m.FetchAPIKeyList(ctx, &APIKeyFilter{})
	require.NoError(t, err)
	require.Len(t, got, total)
	assert.Equal(t, 3, qp.batchCalls) // 500 + 500 + 200
	assert.Equal(t, 0, qp.singleCalls)
	for _, one := range got {
		require.NotNil(t, one.QuotaPlan.Quota)
		assert.Equal(t, float64(*one.QuotaPlanID), *one.QuotaPlan.Quota)
	}

	// 空列表不触发任何批量查询
	keyStore.fetchAPIKeyListFn = func(ctx context.Context, filter *APIKeyFilter) ([]*APIKeyParam, error) {
		return nil, nil
	}
	qp.batchCalls = 0
	got, err = m.FetchAPIKeyList(ctx, &APIKeyFilter{})
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Equal(t, 0, qp.batchCalls)
}

func TestFetchAPIKeyList_BatchErrorRedisDegradeAndFallback(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("db batch error")

	t.Run("batch fetch error aborts list", func(t *testing.T) {
		keyStore := &fakeAPIKeyStorager{
			fetchAPIKeyListFn: func(ctx context.Context, filter *APIKeyFilter) ([]*APIKeyParam, error) {
				return []*APIKeyParam{{Key: ptrString("k"), QuotaPlanID: ptrInt64(1)}}, nil
			},
		}
		qp := &batchQuotaPlanStore{
			fakeQuotaPlanStorager: &fakeQuotaPlanStorager{},
			byIDsFn: func(ctx context.Context, ids []int64) (map[int64]*shared.QuotaPlanParam, error) {
				return nil, boom
			},
		}
		m := NewAPIKeyManager(&fakeTxn{}, keyStore, qp, nil, nil, nil, nil)
		_, err := m.FetchAPIKeyList(ctx, &APIKeyFilter{})
		require.ErrorIs(t, err, boom)
		assert.Equal(t, 0, qp.singleCalls)
	})

	t.Run("redis batch failure degrades without failing list", func(t *testing.T) {
		keyStore := &fakeAPIKeyStorager{
			fetchAPIKeyListFn: func(ctx context.Context, filter *APIKeyFilter) ([]*APIKeyParam, error) {
				return []*APIKeyParam{{Key: ptrString("k"), QuotaPlanID: ptrInt64(1)}}, nil
			},
		}
		qp := &batchQuotaPlanStore{
			fakeQuotaPlanStorager: &fakeQuotaPlanStorager{},
			byIDsFn: func(ctx context.Context, ids []int64) (map[int64]*shared.QuotaPlanParam, error) {
				return map[int64]*shared.QuotaPlanParam{
					1: {Quota: ptrFloat64(100), Unit: ptrString("total_token")},
				}, nil
			},
		}
		cache := &fakeQuotaCache{
			batchGetRemainingFn: func(ctx context.Context, keys []string, unit *string) (map[string]float64, error) {
				return nil, errors.New("redis unavailable")
			},
			getRemainingFn: func(ctx context.Context, key string, unit *string) (float64, error) {
				t.Fatal("list must not call per-key GetRemaining")
				return 0, nil
			},
		}
		m := NewAPIKeyManager(&fakeTxn{}, keyStore, qp, nil, nil, nil, cache)
		got, err := m.FetchAPIKeyList(ctx, &APIKeyFilter{})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, float64(100), *got[0].QuotaPlan.Quota)
	})

	t.Run("non-batch fake falls back to single fetch", func(t *testing.T) {
		keyStore := &fakeAPIKeyStorager{
			fetchAPIKeyListFn: func(ctx context.Context, filter *APIKeyFilter) ([]*APIKeyParam, error) {
				return []*APIKeyParam{
					{Key: ptrString("k1"), QuotaPlanID: ptrInt64(1)},
					{Key: ptrString("k2"), QuotaPlanID: ptrInt64(2)},
				}, nil
			},
		}
		singleCalls := 0
		qp := &fakeQuotaPlanStorager{
			fetchQuotaPlanFn: func(ctx context.Context, id int64) (*shared.QuotaPlanParam, error) {
				singleCalls++
				return &shared.QuotaPlanParam{Quota: ptrFloat64(float64(id * 10))}, nil
			},
		}
		m := NewAPIKeyManager(&fakeTxn{}, keyStore, qp, nil, nil, nil, nil)
		got, err := m.FetchAPIKeyList(ctx, &APIKeyFilter{})
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Equal(t, 2, singleCalls)
		assert.Equal(t, float64(10), *got[0].QuotaPlan.Quota)
		assert.Equal(t, float64(20), *got[1].QuotaPlan.Quota)
	})
}

func TestCountAPIKeyList_Manager(t *testing.T) {
	ctx := context.Background()
	enabled := false
	filter := &APIKeyFilter{Enabled: &enabled, Page: ptrInt(2), PageSize: ptrInt(5)}
	called := 0
	keyStore := &fakeAPIKeyStorager{
		countAPIKeyListFn: func(ctx context.Context, f *APIKeyFilter) (int64, error) {
			called++
			assert.Same(t, filter, f)
			return 17, nil
		},
	}
	cache := &fakeQuotaCache{
		getRemainingFn: func(ctx context.Context, key string, unit *string) (float64, error) {
			t.Fatal("CountAPIKeyList must not read quota cache")
			return 0, nil
		},
	}
	m := NewAPIKeyManager(&fakeTxn{}, keyStore, nil, nil, nil, nil, cache)
	total, err := m.CountAPIKeyList(ctx, filter)
	require.NoError(t, err)
	assert.Equal(t, int64(17), total)
	assert.Equal(t, 1, called)
}
