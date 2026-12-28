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
	"encoding/json"
	"fmt"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	"github.com/rainway-ai-gateway/ai-gateway-api/lib/xcrypto"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/api_key"
	"github.com/rainway-ai-gateway/ai-gateway-api/stateful"
	"github.com/rainway-ai-gateway/ai-gateway-api/storage/rdb/internal/dao"
)

type APIKeyStorager struct {
	dbCtxFactory lib.DBContextFactory
}

func NewAPIKeyStorager(dbCtxFactory lib.DBContextFactory) *APIKeyStorager {
	return &APIKeyStorager{
		dbCtxFactory: dbCtxFactory,
	}
}

var _ api_key.APIKeyStorager = &APIKeyStorager{}

func (rpps *APIKeyStorager) CreateAPIKey(ctx context.Context,
	param *api_key.APIKeyParam) (int64, error) {
	dbCtx, err := rpps.dbCtxFactory(ctx)
	if err != nil {
		return 0, err
	}

	data, err := newAPIKeyDataToParam(param)
	if err != nil {
		return 0, err
	}

	models := []string{"*"}
	if len(param.Models) > 0 {
		models = param.Models
	}
	modelsValue, _ := json.Marshal(models)
	data.AllowedModels = lib.PString(string(modelsValue))

	data.CreatedAt = lib.PTimeNow()

	subnet := []string{"*"}
	if len(param.Subnet) > 0 {
		subnet = param.Subnet
	}
	subnetValue, _ := json.Marshal(subnet)
	data.Subnet = lib.PString(string(subnetValue))

	return dao.TAPIKeyCreate(dbCtx, data)
}

func newAPIKeyDataToParam(param *api_key.APIKeyParam) (*dao.TAPIKeyParam, error) {
	var key, keyHash, keySuffix *string
	if param.Key != nil && *param.Key != "" {
		encKey, err := stateful.EncryptIfEnabled(*param.Key)
		if err != nil {
			return nil, fmt.Errorf("api_key %v: encrypt: %v", param.ID, err)
		}
		key = lib.PString(encKey)
		keyHash = lib.PString(xcrypto.KeyHash(*param.Key))
		keySuffix = lib.PString(keyLast4(*param.Key))
	}
	return &dao.TAPIKeyParam{
		ID:                param.ID,
		Enable:            param.Enable,
		Key:               key,
		KeyHash:           keyHash,
		KeySuffix:         keySuffix,
		Description:       param.Description,
		UnlimitedQuota:    param.UnlimitedQuota,
		ExpiredTime:       param.ExpiredTime,
		ProductName:       param.ProductName,
		EntityID:          param.EntityID,
		QuotaPlanID:       param.QuotaPlanID,
		RateLimitPolicyID: param.RateLimitPolicyID,
		RouteRulesID:      param.RouteRulesID,
		UpdatedAt:         lib.PTimeNow(),
	}, nil
}

func newAPIKeyFilterToParam(filter *api_key.APIKeyFilter) *dao.TAPIKeyParam {
	if filter == nil {
		return nil
	}

	param := &dao.TAPIKeyParam{
		ProductName:    filter.ProductName,
		ID:             filter.ID,
		InnerID:        filter.InnerID,
		QuotaPlanID:    filter.QuotaPlanID,
		RouteRulesID:   filter.RouteRulesID,
		Enable:         filter.Enabled,
		EntityID:       filter.EntityID,
		UnlimitedQuota: filter.UnlimitedQuota,
	}
	// By-value lookup goes through the stable HMAC hash column; the api_key
	// column itself is ciphertext (or legacy plaintext) and not searchable.
	if filter.Key != nil && *filter.Key != "" {
		param.KeyHash = lib.PString(xcrypto.KeyHash(*filter.Key))
	}
	if filter.KeySuffix != nil && *filter.KeySuffix != "" {
		param.KeySuffix = filter.KeySuffix
	}

	if filter.Page != nil && filter.PageSize != nil {
		offset := (*filter.Page - 1) * *filter.PageSize
		param.Limit = []uint{uint(offset), uint(*filter.PageSize)}
	}

	return param
}

func buildAPIKeyListWhere(dbCtx lib.DBContexter, filter *api_key.APIKeyFilter,
	withPage bool) (map[string]interface{}, bool, error) {
	var filterCopy api_key.APIKeyFilter
	extra := &dao.TAPIKeyListExtraCond{}
	if filter != nil {
		filterCopy = *filter
		extra.IDLike = filter.IDLike
		extra.DescriptionLike = filter.DescriptionLike
		extra.QuotaPlanUnlimited = filter.QuotaPlanUnlimited
		extra.RateLimitPolicyEnabled = filter.RateLimitPolicyEnabled
		extra.EntityNameLike = filter.EntityNameLike
		extra.Page = filter.Page
		extra.PageSize = filter.PageSize
		if filter.SortBy != nil {
			extra.SortBy = *filter.SortBy
		}
		if filter.SortOrder != nil {
			extra.SortOrder = *filter.SortOrder
		}
	}
	filterCopy.Page = nil
	filterCopy.PageSize = nil
	return dao.TAPIKeyBuildListWhere(dbCtx, newAPIKeyFilterToParam(&filterCopy), extra, withPage)
}

func (rpps *APIKeyStorager) FetchAPIKeyList(ctx context.Context,
	filter *api_key.APIKeyFilter) ([]*api_key.APIKeyParam, error) {
	dbCtx, err := rpps.dbCtxFactory(ctx)
	if err != nil {
		return nil, err
	}

	whereMap, matchNone, err := buildAPIKeyListWhere(dbCtx, filter, true)
	if err != nil {
		return nil, err
	}
	if matchNone {
		return []*api_key.APIKeyParam{}, nil
	}

	list, err := dao.TAPIKeyListByMap(dbCtx, whereMap)
	if err != nil {
		return nil, err
	}

	var rst []*api_key.APIKeyParam
	for _, one := range list {
		p, err := apiKeyParamToData(one)
		if err != nil {
			return nil, err
		}
		rst = append(rst, p)
	}

	return rst, nil
}

func (rpps *APIKeyStorager) CountAPIKeyList(ctx context.Context,
	filter *api_key.APIKeyFilter) (int64, error) {
	dbCtx, err := rpps.dbCtxFactory(ctx)
	if err != nil {
		return 0, err
	}

	whereMap, matchNone, err := buildAPIKeyListWhere(dbCtx, filter, false)
	if err != nil {
		return 0, err
	}
	if matchNone {
		return 0, nil
	}

	return dao.TAPIKeyCountByMap(dbCtx, whereMap)
}

func apiKeyParamToData(one *dao.TAPIKey) (*api_key.APIKeyParam, error) {
	models := []string{"*"}
	if one.AllowedModels != "" {
		json.Unmarshal([]byte(one.AllowedModels), &models)
	}
	if len(models) == 0 {
		models = []string{"*"}
	}

	subnet := []string{"*"}
	if one.Subnet != "" {
		json.Unmarshal([]byte(one.Subnet), &subnet)
	}
	if len(subnet) == 0 {
		subnet = []string{"*"}
	}

	createTime := one.CreatedAt.Unix()
	updateTime := one.UpdatedAt.Unix()

	key, err := stateful.DecryptIfEnabled(one.Key)
	if err != nil {
		return nil, fmt.Errorf("api_key %s: decrypt: %v", one.ID, err)
	}

	return &api_key.APIKeyParam{
		InnerID:           &one.InnerID,
		ID:                &one.ID,
		Enable:            &one.Enable,
		Key:               &key,
		Description:       &one.Description,
		UnlimitedQuota:    &one.UnlimitedQuota,
		ExpiredTime:       &one.ExpiredTime,
		Models:            models,
		Subnet:            subnet,
		ProductName:       &one.ProductName,
		KeyCreateAt:       &one.CreatedAt,
		CreateTime:        &createTime,
		UpdatedTime:       &updateTime,
		EntityID:          one.EntityID,
		QuotaPlanID:       one.QuotaPlanID,
		RateLimitPolicyID: one.RateLimitPolicyID,
		RouteRulesID:      one.RouteRulesID,
	}, nil
}

func (rpps *APIKeyStorager) DeleteAPIKey(ctx context.Context, filter *api_key.APIKeyFilter) error {
	dbCtx, err := rpps.dbCtxFactory(ctx)
	if err != nil {
		return err
	}

	_, err = dao.TAPIKeyDelete(dbCtx, newAPIKeyFilterToParam(filter))

	return err
}

func (rpps *APIKeyStorager) UpdateAPIKey(ctx context.Context, filter *api_key.APIKeyFilter, param *api_key.APIKeyParam) (int64, error) {
	dbCtx, err := rpps.dbCtxFactory(ctx)
	if err != nil {
		return 0, err
	}

	data, err := newAPIKeyDataToParam(param)
	if err != nil {
		return 0, err
	}

	// Omitted models/subnet stay nil so the DAO layer skips the columns and
	// the existing values are preserved (partial update semantics).
	if len(param.Models) > 0 {
		modelsValue, _ := json.Marshal(param.Models)
		data.AllowedModels = lib.PString(string(modelsValue))
	}
	if len(param.Subnet) > 0 {
		subnetValue, _ := json.Marshal(param.Subnet)
		data.Subnet = lib.PString(string(subnetValue))
	}

	return dao.TAPIKeyUpdate(dbCtx, data, newAPIKeyFilterToParam(filter))
}

func (rpps *APIKeyStorager) CreateAPIKeyToken(ctx context.Context,
	param *api_key.APIKeyTokenParam) (int64, error) {
	dbCtx, err := rpps.dbCtxFactory(ctx)
	if err != nil {
		return 0, err
	}

	return dao.TAPIKeyTokenCreate(dbCtx, &dao.TAPIKeyTokenParam{
		Key:       param.Key,
		CreatedAt: lib.PTimeNow(),
		UpdatedAt: lib.PTimeNow(),
	})
}

func (rpps *APIKeyStorager) UpdateAPIKeyToken(ctx context.Context, filter *api_key.APIKeyTokenFilter, param *api_key.APIKeyTokenParam) error {
	dbCtx, err := rpps.dbCtxFactory(ctx)
	if err != nil {
		return err
	}

	_, err = dao.TAPIKeyTokenUpdate(dbCtx, &dao.TAPIKeyTokenParam{
		Key: param.Key,
	}, &dao.TAPIKeyTokenParam{ID: filter.ID})
	return err
}

func (rpps *APIKeyStorager) FetchAPIKeyTokenList(ctx context.Context,
	filter *api_key.APIKeyTokenFilter) ([]*api_key.APIKeyTokenParam, error) {
	dbCtx, err := rpps.dbCtxFactory(ctx)
	if err != nil {
		return nil, err
	}

	list, err := dao.TAPIKeyTokenList(dbCtx, &dao.TAPIKeyTokenParam{
		Key: filter.Key,
	})
	if err != nil {
		return nil, err
	}

	if len(list) == 0 {
		return nil, nil
	}

	return newAPIKeyTokensDataToParam(list), nil
}

func newAPIKeyTokensDataToParam(list []*dao.TAPIKeyToken) []*api_key.APIKeyTokenParam {
	results := make([]*api_key.APIKeyTokenParam, len(list))
	for i, one := range list {
		results[i] = &api_key.APIKeyTokenParam{
			Key:       &one.Key,
			CreatedAt: &one.CreatedAt,
		}
	}

	return results
}
