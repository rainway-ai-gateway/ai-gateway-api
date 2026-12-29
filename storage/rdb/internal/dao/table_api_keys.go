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
	"time"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	"github.com/rainway-ai-gateway/ai-gateway-api/lib/xerror"
	"github.com/rainway-ai-gateway/ai-gateway-api/stateful"
	"github.com/rainway-ai-gateway/ai-gateway-api/storage/rdb/internal/dao/internal"
)

const tAPIKeyTableName = "api_keys"

type TAPIKey struct {
	InnerID           int64     `db:"inner_id"`
	ID                string    `db:"id"`
	Enable            bool      `db:"enable"`
	Key               string    `db:"api_key"`
	KeyHash           string    `db:"api_key_hash"`
	KeySuffix         string    `db:"key_suffix"`
	Description       string    `db:"description"`
	UnlimitedQuota    bool      `db:"unlimited_quota"`
	ProductName       string    `db:"product_name"`
	ExpiredTime       int64     `db:"expired_time"`
	AllowedModels     string    `db:"allowed_models"`
	Subnet            string    `db:"subnet"`
	EntityID          *string   `db:"entity_id"`
	QuotaPlanID       *int64    `db:"quota_plan_id"`
	RateLimitPolicyID *int64    `db:"rate_limit_policy_id"`
	RouteRulesID      *int64    `db:"route_rules_id"`
	CreatedAt         time.Time `db:"created_at"`
	UpdatedAt         time.Time `db:"updated_at"`
}

// TAPIKeyOne Query One
// return nil, nil if record not existed
func TAPIKeyOne(dbCtx lib.DBContexter, where *TAPIKeyParam) (*TAPIKey, error) {
	t := &TAPIKey{}
	err := internal.QueryOne(dbCtx, tAPIKeyTableName, where, t)
	if err == nil {
		return t, nil
	}
	if xerror.Cause(err) == internal.ErrRecordNotFound {
		return nil, nil
	}
	return nil, err
}

// TAPIKeyList Query Multiple
func TAPIKeyList(dbCtx lib.DBContexter, where *TAPIKeyParam) ([]*TAPIKey, error) {
	t := []*TAPIKey{}
	err := internal.QueryList(dbCtx, tAPIKeyTableName, where, &t)
	if err == nil {
		return t, nil
	}
	if xerror.Cause(err) == internal.ErrRecordNotFound {
		return nil, nil
	}
	return nil, err
}

// TAPIKeyCount returns the number of rows matched by where, ignoring Limit and OrderBy.
func TAPIKeyCount(dbCtx lib.DBContexter, where *TAPIKeyParam) (int64, error) {
	var whereParam TAPIKeyParam
	if where != nil {
		whereParam = *where
	}
	whereParam.Limit = nil
	whereParam.OrderBy = nil
	return tAPIKeyCountWhereMap(dbCtx, internal.Struct2Where(&whereParam))
}

// TAPIKeyListByMap queries rows with a pre-built gendry where map (may include _orderby/_limit).
func TAPIKeyListByMap(dbCtx lib.DBContexter, whereMap map[string]interface{}) ([]*TAPIKey, error) {
	t := []*TAPIKey{}
	if err := internal.QueryListMap(dbCtx, tAPIKeyTableName, whereMap, nil, &t); err != nil {
		if xerror.Cause(err) == internal.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return t, nil
}

// TAPIKeyCountByMap returns the count matched by whereMap, stripping _limit and _orderby
// from a shallow copy so the caller's map is not mutated.
func TAPIKeyCountByMap(dbCtx lib.DBContexter, whereMap map[string]interface{}) (int64, error) {
	countWhere := make(map[string]interface{}, len(whereMap))
	for k, v := range whereMap {
		if k == "_limit" || k == "_orderby" {
			continue
		}
		countWhere[k] = v
	}
	return tAPIKeyCountWhereMap(dbCtx, countWhere)
}

// TAPIKeyListPendingKeySuffix returns rows with empty key_suffix after lastInnerID in
// ascending primary-key order, projecting only the columns needed by backfill.
func TAPIKeyListPendingKeySuffix(dbCtx lib.DBContexter, lastInnerID int64, batchSize uint) ([]*TAPIKey, error) {
	rows := []*TAPIKey{}
	whereMap := map[string]interface{}{
		"inner_id >": lastInnerID,
		"key_suffix": "",
		"_orderby":   "inner_id ASC",
		"_limit":     []uint{batchSize},
	}
	err := internal.QueryListMap(dbCtx, tAPIKeyTableName, whereMap,
		[]string{"inner_id", "api_key", "key_suffix"}, &rows)
	if err != nil {
		if xerror.Cause(err) == internal.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return rows, nil
}

func tAPIKeyCountWhereMap(dbCtx lib.DBContexter, whereMap map[string]interface{}) (int64, error) {
	if len(whereMap) == 0 {
		whereMap = nil
	}

	build := internal.NewSelectBuilder(tAPIKeyTableName, whereMap, []string{"count(*)"})
	sql, args, err := build.Compile()
	if err != nil {
		return 0, xerror.WrapDaoError(err)
	}

	now := time.Now()
	rows, err := dbCtx.Execer().QueryContext(dbCtx, sql, args...)
	record := &stateful.SQLRecord{
		SQL:  sql,
		Args: args,
		Err:  err,
		Cost: time.Since(now),
	}
	defer record.Print(dbCtx)

	if err != nil {
		return 0, xerror.WrapDaoError(err)
	}
	defer rows.Close()

	var count int64
	if rows.Next() {
		if err := rows.Scan(&count); err != nil {
			record.Err = err
			return 0, xerror.WrapDaoError(err)
		}
	}
	if err := rows.Err(); err != nil {
		record.Err = err
		return 0, xerror.WrapDaoError(err)
	}
	return count, nil
}

type TAPIKeyParam struct {
	InnerID *int64 `db:"inner_id"`

	ID                *string    `db:"id"`
	Enable            *bool      `db:"enable"`
	Key               *string    `db:"api_key"`
	KeyHash           *string    `db:"api_key_hash"`
	KeySuffix         *string    `db:"key_suffix"`
	Description       *string    `db:"description"`
	UnlimitedQuota    *bool      `db:"unlimited_quota"`
	ProductName       *string    `db:"product_name"`
	ExpiredTime       *int64     `db:"expired_time"`
	AllowedModels     *string    `db:"allowed_models"`
	Subnet            *string    `db:"subnet"`
	EntityID          *string    `db:"entity_id"`
	QuotaPlanID       *int64     `db:"quota_plan_id"`
	RateLimitPolicyID *int64     `db:"rate_limit_policy_id"`
	RouteRulesID      *int64     `db:"route_rules_id"`
	CreatedAt         *time.Time `db:"created_at"`
	UpdatedAt         *time.Time `db:"updated_at"`

	OrderBy *string `db:"_orderby"`
	Limit   []uint  `db:"_limit"`
}

// TAPIKeyCreate One/Multiple
func TAPIKeyCreate(dbCtx lib.DBContexter, data ...*TAPIKeyParam) (int64, error) {
	if len(data) == 1 {
		if data[0].CreatedAt == nil {
			data[0].CreatedAt = internal.PTimeNow()
		}
		return internal.Create(dbCtx, tAPIKeyTableName, data[0])
	}

	list := make([]interface{}, len(data))
	for i, one := range data {
		if one.CreatedAt == nil {
			one.CreatedAt = internal.PTimeNow()
		}
		list[i] = one
	}

	return internal.Create(dbCtx, tAPIKeyTableName, list...)
}

// TAPIKeyUpdate Update One
func TAPIKeyUpdate(dbCtx lib.DBContexter, val, where *TAPIKeyParam) (int64, error) {
	return internal.Update(dbCtx, tAPIKeyTableName, where, val)
}

// TAPIKeyDelete Delete One/Multiple
func TAPIKeyDelete(dbCtx lib.DBContexter, where *TAPIKeyParam) (int64, error) {
	return internal.Delete(dbCtx, tAPIKeyTableName, where)
}
