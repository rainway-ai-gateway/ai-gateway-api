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
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/shared"
)

type spyBatchQuotaStore struct {
	shared.QuotaPlanStorager
	items       map[int64]*shared.QuotaPlanParam
	batchCalls  int
	singleCalls int
	batchErr    error
	lastIDs     []int64
}

func (s *spyBatchQuotaStore) FetchQuotaPlan(ctx context.Context, id int64) (*shared.QuotaPlanParam, error) {
	s.singleCalls++
	if s.items != nil {
		return s.items[id], nil
	}
	return nil, nil
}

func (s *spyBatchQuotaStore) FetchQuotaPlansByIDs(ctx context.Context, ids []int64) (map[int64]*shared.QuotaPlanParam, error) {
	s.batchCalls++
	s.lastIDs = append(s.lastIDs, ids...)
	if s.batchErr != nil {
		return nil, s.batchErr
	}
	out := make(map[int64]*shared.QuotaPlanParam, len(ids))
	for _, id := range ids {
		if p, ok := s.items[id]; ok {
			out[id] = p
		}
	}
	return out, nil
}

type spyBatchRateStore struct {
	shared.RateLimitPolicyStorager
	items       map[int64]*shared.RateLimitPolicyParam
	batchCalls  int
	singleCalls int
	batchErr    error
}

func (s *spyBatchRateStore) FetchRateLimitPolicy(ctx context.Context, id int64) (*shared.RateLimitPolicyParam, error) {
	s.singleCalls++
	if s.items != nil {
		return s.items[id], nil
	}
	return nil, nil
}

func (s *spyBatchRateStore) FetchRateLimitPoliciesByIDs(ctx context.Context, ids []int64) (map[int64]*shared.RateLimitPolicyParam, error) {
	s.batchCalls++
	if s.batchErr != nil {
		return nil, s.batchErr
	}
	out := make(map[int64]*shared.RateLimitPolicyParam, len(ids))
	for _, id := range ids {
		if p, ok := s.items[id]; ok {
			out[id] = p
		}
	}
	return out, nil
}

type spyBatchRouteStore struct {
	shared.RouteRulesStorager
	items       map[int64]*shared.RouteRulesParam
	batchCalls  int
	singleCalls int
	batchErr    error
}

func (s *spyBatchRouteStore) FetchRouteRulesByID(ctx context.Context, id int64) (*shared.RouteRulesParam, error) {
	s.singleCalls++
	if s.items != nil {
		return s.items[id], nil
	}
	return nil, nil
}

func (s *spyBatchRouteStore) FetchRouteRulesByIDs(ctx context.Context, ids []int64) (map[int64]*shared.RouteRulesParam, error) {
	s.batchCalls++
	if s.batchErr != nil {
		return nil, s.batchErr
	}
	out := make(map[int64]*shared.RouteRulesParam, len(ids))
	for _, id := range ids {
		if r, ok := s.items[id]; ok {
			out[id] = r
		}
	}
	return out, nil
}

func buildEntityListTemplates() []*EntityParam {
	quotaID1, quotaID2, quotaDangling := int64(11), int64(22), int64(999)
	rateID1, rateDangling := int64(101), int64(888)
	routeID1, routeDangling := int64(201), int64(777)
	ent1, ent2, ent3, ent4, ent5 := "e1", "e2", "e3", "e4", "e5"
	return []*EntityParam{
		{EntityID: &ent1, QuotaPlanID: &quotaID1, RateLimitPolicyID: &rateID1, RouteRulesID: &routeID1},
		// Shares quota plan 11 with e1, has dangling rate/route IDs, nil quota? covered below.
		{EntityID: &ent2, QuotaPlanID: &quotaID1, RateLimitPolicyID: &rateDangling, RouteRulesID: &routeDangling},
		// Dangling quota ID, unlimited quota plan? covered with quotaID2 nil-check.
		{EntityID: &ent3, QuotaPlanID: &quotaDangling},
		// All foreign keys nil.
		{EntityID: &ent4},
		// Valid different quota and rate.
		{EntityID: &ent5, QuotaPlanID: &quotaID2, RateLimitPolicyID: &rateID1},
	}
}

func (s *spyBatchQuotaStore) seedDefaults() {
	s.items = map[int64]*shared.QuotaPlanParam{
		11: {Quota: lib.PFloat64(1000), Unit: lib.PString("total_token")},
		22: {Unlimited: lib.PBool(true), Quota: lib.PFloat64(0)},
	}
}

func newStoresForTemplates() (*spyBatchQuotaStore, *spyBatchRateStore, *spyBatchRouteStore) {
	qs := &spyBatchQuotaStore{}
	qs.seedDefaults()
	rs := &spyBatchRateStore{items: map[int64]*shared.RateLimitPolicyParam{
		101: {Enabled: lib.PBool(true)},
	}}
	rrs := &spyBatchRouteStore{items: map[int64]*shared.RouteRulesParam{
		201: {Enabled: lib.PBool(true), Rules: []*shared.AiRouteRuleParam{{}}},
	}}
	return qs, rs, rrs
}

func TestEntityListBatchMatchesSingleJSONAndZeroSingleQueries(t *testing.T) {
	templates := buildEntityListTemplates()
	cache := &fakeQuotaCache{
		batchGetRemainingFn: func(ctx context.Context, keys []string, unit *string) (map[string]float64, error) {
			out := make(map[string]float64, len(keys))
			for _, k := range keys {
				out[k] = 777
			}
			return out, nil
		},
	}

	// Golden from original per-item populateAssociatedData path.
	qs1, rs1, rrs1 := newStoresForTemplates()
	mSingle := NewEntityManager(&fakeTxn{}, nil, nil, qs1, rs1, rrs1, cache)
	golden := make([]*EntityParam, 0, len(templates))
	for _, tmpl := range templates {
		c := *tmpl
		require.NoError(t, mSingle.populateAssociatedData(context.Background(), &c))
		golden = append(golden, &c)
	}
	require.NoError(t, mSingle.populateQuotaBalances(context.Background(), golden))

	// Batch list path through FetchEntityList with non-nil page to test manager pass-through.
	qs2, rs2, rrs2 := newStoresForTemplates()
	entityStore := &fakeEntityStorager{
		listFn: func(ctx context.Context, filter *EntityFilter) ([]*EntityParam, error) {
			out := make([]*EntityParam, 0, len(templates))
			for _, tmpl := range templates {
				c := *tmpl
				out = append(out, &c)
			}
			return out, nil
		},
	}
	mBatch := NewEntityManager(&fakeTxn{}, entityStore, nil, qs2, rs2, rrs2, cache)
	page, size := 1, 20
	got, err := mBatch.FetchEntityList(context.Background(), &EntityFilter{Page: &page, PageSize: &size})
	require.NoError(t, err)

	wantJSON, err := json.Marshal(golden)
	require.NoError(t, err)
	gotJSON, err := json.Marshal(got)
	require.NoError(t, err)
	assert.Equal(t, string(wantJSON), string(gotJSON), "batch output JSON must be byte-identical to single-query populateAssociatedData")

	// Explicit semantics checks for tricky cases.
	require.Len(t, got, 5)
	// e2 has rate/route dangling: RateLimitPolicy nil, RouteRules default non-nil enabled=false rules=[].
	assert.Nil(t, got[1].RateLimitPolicy)
	require.NotNil(t, got[1].RouteRules)
	assert.False(t, *got[1].RouteRules.Enabled)
	assert.NotNil(t, got[1].RouteRules.Rules)
	// e3 has dangling QuotaPlanID: QuotaPlan becomes nil (omitted in JSON).
	assert.Nil(t, got[2].QuotaPlan)
	// e4 all nil foreign keys: defaults preserved.
	require.NotNil(t, got[3].QuotaPlan)
	require.NotNil(t, got[3].RateLimitPolicy)
	require.NotNil(t, got[3].RouteRules)

	// Zero per-item queries on batch path; exactly 1 batch call each, IDs deduplicated.
	assert.Equal(t, 0, qs2.singleCalls)
	assert.Equal(t, 0, rs2.singleCalls)
	assert.Equal(t, 0, rrs2.singleCalls)
	assert.Equal(t, 1, qs2.batchCalls)
	assert.Equal(t, 1, rs2.batchCalls)
	assert.Equal(t, 1, rrs2.batchCalls)
	assert.Len(t, qs2.lastIDs, 3, "unique non-nil quota IDs are exactly {11, 22, 999}")
}

func TestEntityListBatchUniqueIDsAndEmptyList(t *testing.T) {
	templates := buildEntityListTemplates()
	qs, rs, rrs := newStoresForTemplates()
	entityStore := &fakeEntityStorager{listFn: func(ctx context.Context, filter *EntityFilter) ([]*EntityParam, error) {
		return []*EntityParam{}, nil
	}}
	m := NewEntityManager(&fakeTxn{}, entityStore, nil, qs, rs, rrs, nil)
	list, err := m.FetchEntityList(context.Background(), &EntityFilter{})
	require.NoError(t, err)
	assert.NotNil(t, list)
	assert.Len(t, list, 0)
	assert.Equal(t, 0, qs.batchCalls)
	assert.Equal(t, 0, rs.batchCalls)
	assert.Equal(t, 0, rrs.batchCalls)

	// Duplicate quota plan IDs collapse to one unique ID set in batch input.
	entityStore.listFn = func(ctx context.Context, filter *EntityFilter) ([]*EntityParam, error) {
		out := make([]*EntityParam, 0, len(templates))
		for _, tmpl := range templates {
			c := *tmpl
			out = append(out, &c)
		}
		return out, nil
	}
	qs2, rs2, rrs2 := newStoresForTemplates()
	m2 := NewEntityManager(&fakeTxn{}, entityStore, nil, qs2, rs2, rrs2, nil)
	_, err = m2.FetchEntityList(context.Background(), &EntityFilter{})
	require.NoError(t, err)
	uniq := map[int64]bool{}
	for _, id := range qs2.lastIDs {
		uniq[id] = true
	}
	assert.Len(t, qs2.lastIDs, len(uniq), "IDs passed to batch must be unique")
}

func TestEntityListBatchSharedQuotaPlanBalanceIsolation(t *testing.T) {
	qid := int64(50)
	qs := &spyBatchQuotaStore{items: map[int64]*shared.QuotaPlanParam{
		50: {Quota: lib.PFloat64(100), Unit: lib.PString("total_token")},
	}}

	e1, e2 := "e-shared-1", "e-shared-2"
	entityStore := &fakeEntityStorager{listFn: func(ctx context.Context, filter *EntityFilter) ([]*EntityParam, error) {
		return []*EntityParam{{EntityID: &e1, QuotaPlanID: &qid}, {EntityID: &e2, QuotaPlanID: &qid}}, nil
	}}
	cache := &fakeQuotaCache{
		batchGetRemainingFn: func(ctx context.Context, keys []string, unit *string) (map[string]float64, error) {
			out := map[string]float64{}
			for _, k := range keys {
				if k == e1 {
					out[k] = 80
				} else {
					out[k] = 30
				}
			}
			return out, nil
		},
	}
	m := NewEntityManager(&fakeTxn{}, entityStore, nil, qs, nil, nil, cache)
	got, err := m.FetchEntityList(context.Background(), &EntityFilter{})
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.NotSame(t, got[0].QuotaPlan, got[1].QuotaPlan)
	assert.Equal(t, float64(80), *got[0].QuotaPlan.Balance.Remaining)
	assert.Equal(t, float64(20), *got[0].QuotaPlan.Balance.Used)
	assert.Equal(t, float64(30), *got[1].QuotaPlan.Balance.Remaining)
	assert.Equal(t, float64(70), *got[1].QuotaPlan.Balance.Used)
}

func TestEntityListBatchChunkingErrorsAndFallback(t *testing.T) {
	ctx := context.Background()

	// Chunking: 1200 unique quota IDs -> ceil(1200/500) = 3 batch calls, all fetched once.
	qs := &spyBatchQuotaStore{items: map[int64]*shared.QuotaPlanParam{}}
	list := make([]*EntityParam, 1200)
	for i := 0; i < 1200; i++ {
		id := int64(i + 1)
		list[i] = &EntityParam{QuotaPlanID: &id}
	}
	m := NewEntityManager(&fakeTxn{}, nil, nil, qs, nil, nil, nil)
	require.NoError(t, m.populateAssociatedDataBatch(ctx, list))
	assert.Equal(t, 3, qs.batchCalls)
	assert.Equal(t, 0, qs.singleCalls)
	assert.Len(t, qs.lastIDs, 1200)

	// Batch error fails fast.
	sentinel := errors.New("batch quota failure")
	qs.batchErr = sentinel
	err := m.populateAssociatedDataBatch(ctx, []*EntityParam{list[0]})
	assert.ErrorIs(t, err, sentinel)

	// Rate and Route batch errors fail fast too.
	rs := &spyBatchRateStore{batchErr: sentinel}
	m2 := NewEntityManager(&fakeTxn{}, nil, nil, &spyBatchQuotaStore{}, rs, nil, nil)
	rid := int64(1)
	assert.ErrorIs(t, m2.populateAssociatedDataBatch(ctx, []*EntityParam{{RateLimitPolicyID: &rid}}), sentinel)

	rrs := &spyBatchRouteStore{batchErr: sentinel}
	m3 := NewEntityManager(&fakeTxn{}, nil, nil, nil, nil, rrs, nil)
	assert.ErrorIs(t, m3.populateAssociatedDataBatch(ctx, []*EntityParam{{RouteRulesID: &rid}}), sentinel)

	// Redis BatchGetRemaining error degrades gracefully (list data still returned, err nil).
	qsOK := &spyBatchQuotaStore{}
	qsOK.seedDefaults()
	entityStore := &fakeEntityStorager{listFn: func(ctx context.Context, filter *EntityFilter) ([]*EntityParam, error) {
		qid := int64(11)
		eid := "redis-degrade"
		return []*EntityParam{{EntityID: &eid, QuotaPlanID: &qid}}, nil
	}}
	cacheErr := &fakeQuotaCache{
		batchGetRemainingFn: func(ctx context.Context, keys []string, unit *string) (map[string]float64, error) {
			return nil, errors.New("redis down")
		},
	}
	mDegrade := NewEntityManager(&fakeTxn{}, entityStore, nil, qsOK, nil, nil, cacheErr)
	got, err := mDegrade.FetchEntityList(ctx, &EntityFilter{})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.NotNil(t, got[0].EntityID)

	// Fallback path (non-batch mocks) produces same JSON as single populateAssociatedData golden.
	tmpls := buildEntityListTemplates()
	entityStore.listFn = func(ctx context.Context, filter *EntityFilter) ([]*EntityParam, error) {
		out := make([]*EntityParam, 0, len(tmpls))
		for _, tmpl := range tmpls {
			c := *tmpl
			out = append(out, &c)
		}
		return out, nil
	}
	qsF := &fakeSharedQuotaPlanStorager{fetchFn: func(ctx context.Context, id int64) (*shared.QuotaPlanParam, error) {
		return qsOK.items[id], nil
	}}
	rsF := &fakeSharedRateLimitPolicyStorager{fetchFn: func(ctx context.Context, id int64) (*shared.RateLimitPolicyParam, error) {
		if id == 101 {
			return &shared.RateLimitPolicyParam{Enabled: lib.PBool(true)}, nil
		}
		return nil, nil
	}}
	rrsF := &fakeRouteRulesStorager{fetchByIDFn: func(ctx context.Context, id int64) (*shared.RouteRulesParam, error) {
		if id == 201 {
			return &shared.RouteRulesParam{Enabled: lib.PBool(true), Rules: []*shared.AiRouteRuleParam{{}}}, nil
		}
		return nil, nil
	}}
	cacheNoop := &fakeQuotaCache{batchGetRemainingFn: func(ctx context.Context, keys []string, unit *string) (map[string]float64, error) {
		out := make(map[string]float64, len(keys))
		for _, k := range keys {
			out[k] = 777
		}
		return out, nil
	}}
	mFallback := NewEntityManager(&fakeTxn{}, entityStore, nil, qsF, rsF, rrsF, cacheNoop)
	fbList, err := mFallback.FetchEntityList(ctx, &EntityFilter{})
	require.NoError(t, err)

	qsG := &fakeSharedQuotaPlanStorager{fetchFn: qsF.FetchQuotaPlan}
	rsG := &fakeSharedRateLimitPolicyStorager{fetchFn: rsF.FetchRateLimitPolicy}
	rrsG := &fakeRouteRulesStorager{fetchByIDFn: rrsF.FetchRouteRulesByID}
	mGold := NewEntityManager(&fakeTxn{}, nil, nil, qsG, rsG, rrsG, cacheNoop)
	gold := make([]*EntityParam, 0, len(tmpls))
	for _, tmpl := range tmpls {
		c := *tmpl
		require.NoError(t, mGold.populateAssociatedData(ctx, &c))
		gold = append(gold, &c)
	}
	require.NoError(t, mGold.populateQuotaBalances(ctx, gold))
	wantB, err := json.Marshal(gold)
	require.NoError(t, err)
	gotB, err := json.Marshal(fbList)
	require.NoError(t, err)
	assert.Equal(t, string(wantB), string(gotB), "fallback non-batch path output must equal original single populateAssociatedData")
}

func TestEntityCountEntityListManager(t *testing.T) {

	// Manager CountEntityList must call storager only (no associations, no Redis cache).
	cacheCalled := false
	cache := &fakeQuotaCache{batchGetRemainingFn: func(ctx context.Context, keys []string, unit *string) (map[string]float64, error) {
		cacheCalled = true
		return nil, nil
	}}
	cs := &countSpyEntityStore{count: int64(42)}
	m := NewEntityManager(&fakeTxn{}, cs, nil, nil, nil, nil, cache)
	got, err := m.CountEntityList(context.Background(), &EntityFilter{Page: lib.PInt(2), PageSize: lib.PInt(10)})
	require.NoError(t, err)
	assert.Equal(t, int64(42), got)
	assert.Equal(t, 1, cs.countCalls)
	assert.False(t, cacheCalled)

	sentinel := errors.New("count db error")
	cs.err = sentinel
	_, err = m.CountEntityList(context.Background(), nil)
	assert.ErrorIs(t, err, sentinel)
}

type countSpyEntityStore struct {
	EntityStorager
	count      int64
	err        error
	countCalls int
	gotFilter  *EntityFilter
}

func (s *countSpyEntityStore) CountEntityList(ctx context.Context, filter *EntityFilter) (int64, error) {
	s.countCalls++
	s.gotFilter = filter
	return s.count, s.err
}
