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

package api_key

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"unicode"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib/xmask"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/api_key"
	"github.com/rainway-ai-gateway/ai-gateway-api/stateful/container"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib/xerror"
	"github.com/rainway-ai-gateway/ai-gateway-api/lib/xreq"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/iauth"
)

var ListRoute = &xreq.Endpoint{
	Path:       "/api-keys",
	Method:     http.MethodGet,
	Handler:    xreq.Convert(ListAction),
	Authorizer: iauth.FA(iauth.FeatureAPIKey, iauth.ActionReadAll),
}

var _ xreq.Handler = OneAction

type APIKeyListReq struct {
	Page                   *int    `form:"page"`
	PageSize               *int    `form:"page_size"`
	Enabled                *bool   `form:"enabled"`
	EntityID               *string `form:"entity_id"`
	UnlimitedQuota         *bool   `form:"unlimited_quota"`
	ID                     *string `form:"id"`
	Key                    *string `form:"key"`
	KeySuffix              *string `form:"key_suffix"`
	Description            *string `form:"description"`
	QuotaPlanUnlimited     *bool   `form:"quota_plan_unlimited"`
	RateLimitPolicyEnabled *bool   `form:"rate_limit_policy_enabled"`
	EntityName             *string `form:"entity_name"`
	SortBy                 *string `form:"sort_by"`
	SortOrder              *string `form:"sort_order"`
}

var apiKeySortByWhitelist = map[string]struct{}{
	"id":          {},
	"description": {},
	"enabled":     {},
	"create_time": {},
}

type APIKeyListResponse struct {
	List       []*api_key.APIKeyParam `json:"list"`
	Pagination struct {
		Page     int `json:"page"`
		PageSize int `json:"page_size"`
		Total    int `json:"total"`
	} `json:"pagination"`
}

func ListAction(req *http.Request) (interface{}, error) {
	listReq := &APIKeyListReq{}
	if err := xreq.BindForm(req, listReq); err != nil {
		return nil, err
	}

	if err := xreq.ValidatePagination(listReq.Page, listReq.PageSize); err != nil {
		return nil, err
	}

	if listReq.EntityID != nil && len(*listReq.EntityID) > 64 {
		return nil, xerror.WrapParamErrorWithMsg("%s", fmt.Sprintf("entity_id must be <= 64 characters, got %d", len(*listReq.EntityID)))
	}

	for _, item := range []struct {
		name string
		val  *string
		max  int
	}{
		{"id", listReq.ID, 255},
		{"key", listReq.Key, 255},
		{"description", listReq.Description, 512},
		{"entity_name", listReq.EntityName, 512},
	} {
		if item.val != nil && len(*item.val) > item.max {
			return nil, xerror.WrapParamErrorWithMsg("%s must be <= %d characters, got %d", item.name, item.max, len(*item.val))
		}
	}

	keySuffix := ""
	if listReq.KeySuffix != nil {
		keySuffix = *listReq.KeySuffix
	}
	if keySuffix != "" {
		if len(keySuffix) != 4 || strings.IndexFunc(keySuffix, unicode.IsSpace) >= 0 {
			return nil, xerror.WrapParamErrorWithMsg("key_suffix must be 4 non-whitespace characters, got %s", keySuffix)
		}
	}
	fullKey := ""
	if listReq.Key != nil {
		fullKey = *listReq.Key
	}
	if fullKey != "" && keySuffix != "" {
		return nil, xerror.WrapParamErrorWithMsg("key and key_suffix are mutually exclusive")
	}

	sortBy := ""
	if listReq.SortBy != nil {
		sortBy = strings.TrimSpace(*listReq.SortBy)
	}
	sortOrder := ""
	if listReq.SortOrder != nil {
		sortOrder = strings.ToLower(strings.TrimSpace(*listReq.SortOrder))
	}
	if sortBy != "" {
		if _, ok := apiKeySortByWhitelist[sortBy]; !ok {
			return nil, xerror.WrapParamErrorWithMsg("sort_by must be one of [id description enabled create_time], got %s", sortBy)
		}
		if sortOrder == "" {
			sortOrder = "asc"
		}
		if sortOrder != "asc" && sortOrder != "desc" {
			return nil, xerror.WrapParamErrorWithMsg("sort_order must be asc or desc, got %s", sortOrder)
		}
	} else if sortOrder != "" {
		return nil, xerror.WrapParamErrorWithMsg("sort_order requires sort_by")
	}

	page, pageSize := xreq.ResolvePagination(listReq.Page, listReq.PageSize)

	productName := defaultProductName

	filter := &api_key.APIKeyFilter{
		ProductName:            &productName,
		Enabled:                listReq.Enabled,
		EntityID:               listReq.EntityID,
		UnlimitedQuota:         listReq.UnlimitedQuota,
		IDLike:                 listReq.ID,
		Key:                    listReq.Key,
		KeySuffix:              listReq.KeySuffix,
		DescriptionLike:        listReq.Description,
		QuotaPlanUnlimited:     listReq.QuotaPlanUnlimited,
		RateLimitPolicyEnabled: listReq.RateLimitPolicyEnabled,
		EntityNameLike:         listReq.EntityName,
		Page:                   &page,
		PageSize:               &pageSize,
	}
	if sortBy != "" {
		filter.SortBy = &sortBy
		filter.SortOrder = &sortOrder
	}

	list, err := container.APIKeyManager.FetchAPIKeyList(req.Context(), filter)
	if err != nil {
		return nil, err
	}

	list, err = newResponse(req.Context(), list)
	if err != nil {
		return nil, err
	}

	// total counts the whole filtered collection via COUNT(*) without loading
	// or populating unpaginated rows (issue #337).
	total, err := container.APIKeyManager.CountAPIKeyList(req.Context(), filter)
	if err != nil {
		return nil, err
	}

	if list == nil {
		list = []*api_key.APIKeyParam{}
	}

	resp := &APIKeyListResponse{
		List: list,
	}
	resp.Pagination.Page = page
	resp.Pagination.PageSize = pageSize
	resp.Pagination.Total = int(total)

	return resp, nil
}

func newResponse(ctx context.Context, list []*api_key.APIKeyParam) ([]*api_key.APIKeyParam, error) {
	v, err := iauth.MustGetVisitor(ctx)
	if err != nil {
		return nil, err
	}
	readonly := v.IsSystemReadonly()

	if readonly {
		for _, one := range list {
			if one.Key != nil {
				*one.Key = xmask.Secret(*one.Key)
			}
		}
	}

	return list, nil
}
