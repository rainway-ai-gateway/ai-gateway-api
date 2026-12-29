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
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib/xmask"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/api_key"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/iauth"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/shared"
	"github.com/rainway-ai-gateway/ai-gateway-api/stateful/container"
)

type listFakeTxn struct{}

func (listFakeTxn) AtomExecute(ctx context.Context, do func(context.Context) error) error {
	return do(ctx)
}

type listFakeKeyStorager struct {
	api_key.APIKeyStorager
	list       []*api_key.APIKeyParam
	total      int64
	listCalls  int
	countCalls int
	gotCountF  *api_key.APIKeyFilter
}

func (f *listFakeKeyStorager) FetchAPIKeyList(ctx context.Context, filter *api_key.APIKeyFilter) ([]*api_key.APIKeyParam, error) {
	f.listCalls++
	return f.list, nil
}

func (f *listFakeKeyStorager) CountAPIKeyList(ctx context.Context, filter *api_key.APIKeyFilter) (int64, error) {
	f.countCalls++
	f.gotCountF = filter
	return f.total, nil
}

type listCountingQuotaCache struct {
	getRemainingCalls      int
	batchGetRemainingCalls int
}

func (c *listCountingQuotaCache) GetRemaining(ctx context.Context, key string, unit *string) (float64, error) {
	c.getRemainingCalls++
	return 0, errors.New("per-key GetRemaining must not be called")
}

func (c *listCountingQuotaCache) BatchGetRemaining(ctx context.Context, keys []string, unit *string) (map[string]float64, error) {
	c.batchGetRemainingCalls++
	rst := make(map[string]float64, len(keys))
	for _, k := range keys {
		rst[k] = 75
	}
	return rst, nil
}

func (c *listCountingQuotaCache) SetRemaining(ctx context.Context, key string, quota *float64, unit *string) error {
	return nil
}

func (c *listCountingQuotaCache) ResetToQuota(ctx context.Context, key string, quota *float64, unit *string) error {
	return nil
}

func (c *listCountingQuotaCache) ResetToQuotaAtomic(ctx context.Context, key string, quota *float64, unit *string) error {
	return nil
}

func (c *listCountingQuotaCache) DeleteKeys(ctx context.Context, keys []string) error {
	return nil
}

func TestListAction_CountAndNoPerKeyRedis(t *testing.T) {
	quotaVal := float64(100)

	newStorager := func() *listFakeKeyStorager {
		return &listFakeKeyStorager{
			list: []*api_key.APIKeyParam{
				{ID: libString("ak-1"), Key: libString("ak-1234567890abcd"), QuotaPlan: &shared.QuotaPlanParam{Quota: &quotaVal}},
				{ID: libString("ak-2"), Key: libString("ak-abcdefghijkl"), QuotaPlan: &shared.QuotaPlanParam{Quota: &quotaVal}},
			},
			total: 42,
		}
	}

	t.Run("admin uses count and batch balance only", func(t *testing.T) {
		st := newStorager()
		cache := &listCountingQuotaCache{}
		oldMgr, oldCache := container.APIKeyManager, container.QuotaCacheSingleton
		container.APIKeyManager = api_key.NewAPIKeyManager(listFakeTxn{}, st, nil, nil, nil, nil, cache)
		container.QuotaCacheSingleton = cache
		t.Cleanup(func() {
			container.APIKeyManager = oldMgr
			container.QuotaCacheSingleton = oldCache
		})

		req := httptest.NewRequest("GET", "/open-api/v1/api-keys?enabled=true&page=1&page_size=20", nil)
		ctx := iauth.NewVisitorContext(req.Context(), &iauth.Visitor{
			User: &iauth.User{Name: "admin", Admin: true},
		})
		got, err := ListAction(req.WithContext(ctx))
		require.NoError(t, err)

		resp, ok := got.(*APIKeyListResponse)
		require.True(t, ok)
		assert.Equal(t, 42, resp.Pagination.Total)
		assert.Equal(t, 1, resp.Pagination.Page)
		assert.Equal(t, 20, resp.Pagination.PageSize)
		require.Len(t, resp.List, 2)
		assert.Equal(t, "ak-1234567890abcd", *resp.List[0].Key)

		assert.Equal(t, 1, st.listCalls)
		assert.Equal(t, 1, st.countCalls)
		require.NotNil(t, st.gotCountF)
		require.NotNil(t, st.gotCountF.Enabled)
		assert.True(t, *st.gotCountF.Enabled)

		assert.Equal(t, 0, cache.getRemainingCalls)
		assert.Equal(t, 1, cache.batchGetRemainingCalls)
		require.NotNil(t, resp.List[0].QuotaPlan.Balance)
		assert.Equal(t, float64(75), *resp.List[0].QuotaPlan.Balance.Remaining)
		assert.Nil(t, resp.List[0].RemainingQuota)
	})

	t.Run("readonly masks key without touching quota cache per key", func(t *testing.T) {
		st := newStorager()
		cache := &listCountingQuotaCache{}
		oldMgr, oldCache := container.APIKeyManager, container.QuotaCacheSingleton
		container.APIKeyManager = api_key.NewAPIKeyManager(listFakeTxn{}, st, nil, nil, nil, nil, cache)
		container.QuotaCacheSingleton = cache
		t.Cleanup(func() {
			container.APIKeyManager = oldMgr
			container.QuotaCacheSingleton = oldCache
		})

		req := httptest.NewRequest("GET", "/open-api/v1/api-keys", nil)
		ctx := iauth.NewVisitorContext(req.Context(), &iauth.Visitor{
			User: &iauth.User{Name: "viewer", Scopes: []string{iauth.ScopeSystemReadonly}},
		})
		got, err := ListAction(req.WithContext(ctx))
		require.NoError(t, err)

		resp, ok := got.(*APIKeyListResponse)
		require.True(t, ok)
		require.Len(t, resp.List, 2)
		assert.Equal(t, xmask.Secret("ak-1234567890abcd"), *resp.List[0].Key)
		assert.Equal(t, 0, cache.getRemainingCalls)
		assert.Equal(t, 1, cache.batchGetRemainingCalls)
	})
}

func libString(s string) *string { return &s }
