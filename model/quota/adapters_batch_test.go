// Copyright(c) 2026 The Rainway AI Gateway (壬远AI网关) Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package quota

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/rate_limit_policy"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/shared"
)

func TestQuotaPlanStoragerAdapter_FetchQuotaPlansByIDs(t *testing.T) {
	ctx := context.Background()

	t.Run("empty ids short circuits", func(t *testing.T) {
		inner := &fakeQuotaPlanStorager{
			listFn: func(ctx context.Context, filter *QuotaPlanFilter) ([]*QuotaPlanParam, error) {
				t.Fatal("FetchQuotaPlanList must not be called for empty ids")
				return nil, nil
			},
		}
		adapter := NewQuotaPlanStoragerAdapter(inner).(*quotaPlanStoragerAdapter)
		got, err := adapter.FetchQuotaPlansByIDs(ctx, nil)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("batch maps by id and matches single conversion", func(t *testing.T) {
		id1, id2 := int64(1), int64(2)
		inner := &fakeQuotaPlanStorager{
			listFn: func(ctx context.Context, filter *QuotaPlanFilter) ([]*QuotaPlanParam, error) {
				assert.Equal(t, []int64{1, 2}, filter.IDs)
				assert.Nil(t, filter.ID)
				return []*QuotaPlanParam{
					{ID: &id1, Quota: lib.PFloat64(100), Unit: lib.PString("total_token"), Unlimited: lib.PBool(false)},
					{ID: &id2, Quota: lib.PFloat64(200), Unit: lib.PString("RMB"), Unlimited: lib.PBool(true)},
				}, nil
			},
		}
		adapter := NewQuotaPlanStoragerAdapter(inner).(*quotaPlanStoragerAdapter)
		got, err := adapter.FetchQuotaPlansByIDs(ctx, []int64{1, 2})
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Equal(t, float64(100), *got[1].Quota)
		assert.Equal(t, "RMB", *got[2].Unit)

		inner.fetchFn = func(ctx context.Context, filter *QuotaPlanFilter) (*QuotaPlanParam, error) {
			return &QuotaPlanParam{ID: filter.ID, Quota: lib.PFloat64(100), Unit: lib.PString("total_token"), Unlimited: lib.PBool(false)}, nil
		}
		single, err := adapter.FetchQuotaPlan(ctx, 1)
		require.NoError(t, err)
		assert.Equal(t, single, got[1])
	})

	t.Run("batch error propagated", func(t *testing.T) {
		boom := errors.New("db error")
		inner := &fakeQuotaPlanStorager{
			listFn: func(ctx context.Context, filter *QuotaPlanFilter) ([]*QuotaPlanParam, error) {
				return nil, boom
			},
		}
		adapter := NewQuotaPlanStoragerAdapter(inner).(*quotaPlanStoragerAdapter)
		_, err := adapter.FetchQuotaPlansByIDs(ctx, []int64{1})
		require.ErrorIs(t, err, boom)
	})
}

func TestRateLimitPolicyStoragerAdapter_FetchRateLimitPoliciesByIDs(t *testing.T) {
	ctx := context.Background()

	t.Run("empty ids short circuits", func(t *testing.T) {
		inner := &fakeRateLimitPolicyStorager{
			listFn: func(ctx context.Context, filter *rate_limit_policy.RateLimitPolicyFilter) ([]*rate_limit_policy.RateLimitPolicyParam, error) {
				t.Fatal("FetchRateLimitPolicyList must not be called for empty ids")
				return nil, nil
			},
		}
		adapter, ok := NewRateLimitPolicyStoragerAdapter(inner).(interface {
			FetchRateLimitPoliciesByIDs(ctx context.Context, ids []int64) (map[int64]*shared.RateLimitPolicyParam, error)
		})
		require.True(t, ok)
		got, err := adapter.FetchRateLimitPoliciesByIDs(ctx, nil)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("batch conversion keeps non-nil empty tpm/rpm slices", func(t *testing.T) {
		id1, id2 := int64(11), int64(12)
		enabled := true
		inner := &fakeRateLimitPolicyStorager{
			listFn: func(ctx context.Context, filter *rate_limit_policy.RateLimitPolicyFilter) ([]*rate_limit_policy.RateLimitPolicyParam, error) {
				assert.Equal(t, []int64{11, 12}, filter.IDs)
				return []*rate_limit_policy.RateLimitPolicyParam{
					{ID: &id1, Enabled: &enabled},
					{ID: &id2, Enabled: &enabled, TpmConfigs: []rate_limit_policy.TPMConfig{{Name: "t", Model: "*", MaxTokens: 10}}},
				}, nil
			},
		}
		adapter, ok := NewRateLimitPolicyStoragerAdapter(inner).(interface {
			FetchRateLimitPoliciesByIDs(ctx context.Context, ids []int64) (map[int64]*shared.RateLimitPolicyParam, error)
		})
		require.True(t, ok)
		got, err := adapter.FetchRateLimitPoliciesByIDs(ctx, []int64{11, 12})
		require.NoError(t, err)
		require.Len(t, got, 2)
		require.NotNil(t, got[11].Rules)
		assert.NotNil(t, got[11].Rules.TpmConfigs)
		assert.NotNil(t, got[11].Rules.RpmConfigs)
		assert.Empty(t, got[11].Rules.TpmConfigs)
		require.Len(t, got[12].Rules.TpmConfigs, 1)
		assert.Equal(t, "t", got[12].Rules.TpmConfigs[0].Name)
	})
}
