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

package entity_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/rainway-ai-gateway/ai-gateway-api/model/quota"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/rate_limit_policy"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/shared"
	routeRulesStorage "github.com/rainway-ai-gateway/ai-gateway-api/storage/rdb/route_rules"
)

func TestEntityListProductionBatchInterfaces(t *testing.T) {
	// Production adapters and concrete route_rules storager implement the batch fetchers
	// asserted by EntityManager narrow interfaces (same wiring as stateful/container/rdb).
	qpAdapter := quota.NewQuotaPlanStoragerAdapter(nil)
	_, okQ := qpAdapter.(interface {
		FetchQuotaPlansByIDs(ctx context.Context, ids []int64) (map[int64]*shared.QuotaPlanParam, error)
	})
	assert.True(t, okQ, "production QuotaPlan adapter must implement FetchQuotaPlansByIDs")

	rlAdapter := rate_limit_policy.NewRateLimitPolicyStoragerAdapter(nil)
	_, okR := rlAdapter.(interface {
		FetchRateLimitPoliciesByIDs(ctx context.Context, ids []int64) (map[int64]*shared.RateLimitPolicyParam, error)
	})
	assert.True(t, okR, "production RateLimitPolicy adapter must implement FetchRateLimitPoliciesByIDs")

	var _ interface {
		FetchRouteRulesByIDs(ctx context.Context, ids []int64) (map[int64]*shared.RouteRulesParam, error)
	} = (*routeRulesStorage.RouteRulesStorager)(nil)
}
