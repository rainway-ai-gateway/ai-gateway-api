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

	"github.com/rainway-ai-gateway/ai-gateway-api/model/shared"
)

const entityListBatchChunkSize = 500

type quotaPlanBatchFetcher interface {
	FetchQuotaPlansByIDs(ctx context.Context, ids []int64) (map[int64]*shared.QuotaPlanParam, error)
}

type rateLimitPolicyBatchFetcher interface {
	FetchRateLimitPoliciesByIDs(ctx context.Context, ids []int64) (map[int64]*shared.RateLimitPolicyParam, error)
}

type routeRulesBatchFetcher interface {
	FetchRouteRulesByIDs(ctx context.Context, ids []int64) (map[int64]*shared.RouteRulesParam, error)
}

func (m *EntityManager) populateAssociatedDataBatch(ctx context.Context, list []*EntityParam) error {
	if len(list) == 0 {
		return nil
	}
	quotaPlanSet := make(map[int64]struct{})
	rateLimitSet := make(map[int64]struct{})
	routeRulesSet := make(map[int64]struct{})
	for _, one := range list {
		if one == nil {
			continue
		}
		if one.QuotaPlan == nil {
			one.QuotaPlan = &shared.QuotaPlanParam{}
		}
		if one.RateLimitPolicy == nil {
			one.RateLimitPolicy = &shared.RateLimitPolicyParam{}
		}
		if one.RouteRules == nil {
			one.RouteRules = &shared.RouteRulesParam{}
		}
		if one.RouteRules.Enabled == nil {
			enabled := false
			one.RouteRules.Enabled = &enabled
		}
		if one.RouteRules.Rules == nil {
			one.RouteRules.Rules = []*shared.AiRouteRuleParam{}
		}
		if one.QuotaPlanID != nil {
			quotaPlanSet[*one.QuotaPlanID] = struct{}{}
		}
		if one.RateLimitPolicyID != nil {
			rateLimitSet[*one.RateLimitPolicyID] = struct{}{}
		}
		if one.RouteRulesID != nil {
			routeRulesSet[*one.RouteRulesID] = struct{}{}
		}
	}

	if err := m.batchEntityQuotaPlans(ctx, list, quotaPlanSet); err != nil {
		return err
	}
	if err := m.batchEntityRateLimitPolicies(ctx, list, rateLimitSet); err != nil {
		return err
	}
	return m.batchEntityRouteRules(ctx, list, routeRulesSet)
}

func int64SetToSlice(set map[int64]struct{}) []int64 {
	ids := make([]int64, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	return ids
}

func (m *EntityManager) batchEntityQuotaPlans(ctx context.Context, list []*EntityParam, idSet map[int64]struct{}) error {
	if m.quotaPlanStorager == nil || len(idSet) == 0 {
		return nil
	}
	if bf, ok := m.quotaPlanStorager.(quotaPlanBatchFetcher); ok {
		ids := int64SetToSlice(idSet)
		plans := make(map[int64]*shared.QuotaPlanParam, len(ids))
		for start := 0; start < len(ids); start += entityListBatchChunkSize {
			end := start + entityListBatchChunkSize
			if end > len(ids) {
				end = len(ids)
			}
			part, err := bf.FetchQuotaPlansByIDs(ctx, ids[start:end])
			if err != nil {
				return err
			}
			for id, p := range part {
				plans[id] = p
			}
		}
		for _, one := range list {
			if one == nil || one.QuotaPlanID == nil {
				continue
			}
			if p, hit := plans[*one.QuotaPlanID]; hit && p != nil {
				planCopy := *p
				planCopy.Balance = nil
				one.QuotaPlan = &planCopy
			} else {
				one.QuotaPlan = nil
			}
		}
		return nil
	}
	for _, one := range list {
		if one == nil || one.QuotaPlanID == nil {
			continue
		}
		plan, err := m.quotaPlanStorager.FetchQuotaPlan(ctx, *one.QuotaPlanID)
		if err != nil {
			return err
		}
		one.QuotaPlan = plan
	}
	return nil
}

func (m *EntityManager) batchEntityRateLimitPolicies(ctx context.Context, list []*EntityParam, idSet map[int64]struct{}) error {
	if m.rateLimitPolicyStorager == nil || len(idSet) == 0 {
		return nil
	}
	if bf, ok := m.rateLimitPolicyStorager.(rateLimitPolicyBatchFetcher); ok {
		ids := int64SetToSlice(idSet)
		policies := make(map[int64]*shared.RateLimitPolicyParam, len(ids))
		for start := 0; start < len(ids); start += entityListBatchChunkSize {
			end := start + entityListBatchChunkSize
			if end > len(ids) {
				end = len(ids)
			}
			part, err := bf.FetchRateLimitPoliciesByIDs(ctx, ids[start:end])
			if err != nil {
				return err
			}
			for id, p := range part {
				policies[id] = p
			}
		}
		for _, one := range list {
			if one == nil || one.RateLimitPolicyID == nil {
				continue
			}
			if p, hit := policies[*one.RateLimitPolicyID]; hit && p != nil {
				policyCopy := *p
				one.RateLimitPolicy = &policyCopy
			} else {
				one.RateLimitPolicy = nil
			}
		}
		return nil
	}
	for _, one := range list {
		if one == nil || one.RateLimitPolicyID == nil {
			continue
		}
		policy, err := m.rateLimitPolicyStorager.FetchRateLimitPolicy(ctx, *one.RateLimitPolicyID)
		if err != nil {
			return err
		}
		one.RateLimitPolicy = policy
	}
	return nil
}

func (m *EntityManager) batchEntityRouteRules(ctx context.Context, list []*EntityParam, idSet map[int64]struct{}) error {
	if m.routeRulesStorager == nil || len(idSet) == 0 {
		return nil
	}
	if bf, ok := m.routeRulesStorager.(routeRulesBatchFetcher); ok {
		ids := int64SetToSlice(idSet)
		rules := make(map[int64]*shared.RouteRulesParam, len(ids))
		for start := 0; start < len(ids); start += entityListBatchChunkSize {
			end := start + entityListBatchChunkSize
			if end > len(ids) {
				end = len(ids)
			}
			part, err := bf.FetchRouteRulesByIDs(ctx, ids[start:end])
			if err != nil {
				return err
			}
			for id, r := range part {
				rules[id] = r
			}
		}
		for _, one := range list {
			if one == nil || one.RouteRulesID == nil {
				continue
			}
			if r, hit := rules[*one.RouteRulesID]; hit && r != nil {
				one.RouteRules = r
			}
		}
		return nil
	}
	for _, one := range list {
		if one == nil || one.RouteRulesID == nil {
			continue
		}
		rules, err := m.routeRulesStorager.FetchRouteRulesByID(ctx, *one.RouteRulesID)
		if err != nil {
			return err
		}
		if rules != nil {
			one.RouteRules = rules
		}
	}
	return nil
}
