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

package dao

import (
	"strings"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	"github.com/rainway-ai-gateway/ai-gateway-api/storage/rdb/internal/dao/internal"
)

// TAPIKeyListExtraCond holds list-only filters and sort inputs that do not map to
// single struct tags (fuzzy LIKE and associated-column pre-resolved IN conditions).
type TAPIKeyListExtraCond struct {
	IDLike                 *string
	DescriptionLike        *string
	QuotaPlanUnlimited     *bool
	RateLimitPolicyEnabled *bool
	EntityNameLike         *string
	SortBy                 string
	SortOrder              string
	Page                   *int
	PageSize               *int
}

var apiKeyOrderByColumnWhitelist = map[string]string{
	"id":          "id",
	"description": "description",
	"enabled":     "enable",
	"create_time": "created_at",
}

// TAPIKeyBuildListWhere builds one shared WHERE map for paginated list and COUNT queries.
// It returns matchNone=true when a positive associated filter resolves to an empty ID set
// so callers can short-circuit without issuing an invalid `IN ()` query.
func TAPIKeyBuildListWhere(dbCtx lib.DBContexter, baseParam *TAPIKeyParam, extra *TAPIKeyListExtraCond,
	withPage bool) (map[string]interface{}, bool, error) {
	whereMap := make(map[string]interface{})
	if baseParam != nil {
		baseCopy := *baseParam
		baseCopy.Limit = nil
		baseCopy.OrderBy = nil
		for k, v := range internal.Struct2Where(&baseCopy) {
			whereMap[k] = v
		}
	}
	if extra == nil {
		return whereMap, false, nil
	}

	if extra.IDLike != nil && *extra.IDLike != "" {
		whereMap["id like"] = "%" + *extra.IDLike + "%"
	}
	if extra.DescriptionLike != nil && *extra.DescriptionLike != "" {
		whereMap["description like"] = "%" + *extra.DescriptionLike + "%"
	}
	if extra.QuotaPlanUnlimited != nil {
		ids, err := TQuotaPlanIDsByUnlimited(dbCtx, *extra.QuotaPlanUnlimited)
		if err != nil {
			return nil, false, err
		}
		if *extra.QuotaPlanUnlimited {
			if len(ids) == 0 {
				return nil, true, nil
			}
			whereMap["quota_plan_id in"] = ids
		} else {
			// COALESCE maps NULL foreign keys to 0 (never an AUTO_INCREMENT PK) so
			// keys without a quota plan are included in the "limited" group (UI parity).
			vals := make([]interface{}, 0, len(ids)+1)
			vals = append(vals, int64(0))
			for _, id := range ids {
				vals = append(vals, id)
			}
			whereMap["COALESCE(quota_plan_id,0) in"] = vals
		}
	}
	if extra.RateLimitPolicyEnabled != nil {
		ids, err := TRateLimitPolicyIDsByEnabled(dbCtx, *extra.RateLimitPolicyEnabled)
		if err != nil {
			return nil, false, err
		}
		if *extra.RateLimitPolicyEnabled {
			if len(ids) == 0 {
				return nil, true, nil
			}
			whereMap["rate_limit_policy_id in"] = ids
		} else {
			vals := make([]interface{}, 0, len(ids)+1)
			vals = append(vals, int64(0))
			for _, id := range ids {
				vals = append(vals, id)
			}
			whereMap["COALESCE(rate_limit_policy_id,0) in"] = vals
		}
	}
	if extra.EntityNameLike != nil && *extra.EntityNameLike != "" {
		entityIDs, err := TEntityIDsByNameLike(dbCtx, "%"+*extra.EntityNameLike+"%")
		if err != nil {
			return nil, false, err
		}
		if len(entityIDs) == 0 {
			return nil, true, nil
		}
		whereMap["entity_id in"] = entityIDs
	}

	if !withPage {
		return whereMap, false, nil
	}

	orderBy := "inner_id ASC"
	if extra.SortBy != "" {
		if col, ok := apiKeyOrderByColumnWhitelist[extra.SortBy]; ok {
			dir := "ASC"
			if strings.EqualFold(extra.SortOrder, "desc") {
				dir = "DESC"
			}
			orderBy = col + " " + dir + ", inner_id ASC"
		}
	}
	whereMap["_orderby"] = orderBy
	if extra.Page != nil && extra.PageSize != nil && *extra.PageSize > 0 {
		offset := (*extra.Page - 1) * *extra.PageSize
		if offset < 0 {
			offset = 0
		}
		whereMap["_limit"] = []uint{uint(offset), uint(*extra.PageSize)}
	}
	return whereMap, false, nil
}
