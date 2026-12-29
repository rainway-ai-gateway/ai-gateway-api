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

const tEntityTableName = "entities"

type TEntity struct {
	ID                int64     `db:"id"`
	EntityID          string    `db:"entity_id"`
	Name              string    `db:"name"`
	Description       string    `db:"description"`
	Type              string    `db:"type"`
	ParentID          *string   `db:"parent_id"`
	AllowModels       string    `db:"allow_models"`
	BlockModels       string    `db:"block_models"`
	QuotaPlanID       *int64    `db:"quota_plan_id"`
	RateLimitPolicyID *int64    `db:"rate_limit_policy_id"`
	RouteRulesID      *int64    `db:"route_rules_id"`
	CreatedAt         time.Time `db:"created_at"`
	UpdatedAt         time.Time `db:"updated_at"`
}

// TEntityOne Query One
// return nil, nil if record not existed
func TEntityOne(dbCtx lib.DBContexter, where *TEntityParam) (*TEntity, error) {
	t := &TEntity{}
	err := internal.QueryOne(dbCtx, tEntityTableName, where, t)
	if err == nil {
		return t, nil
	}
	if xerror.Cause(err) == internal.ErrRecordNotFound {
		return nil, nil
	}
	return nil, err
}

// TEntityList Query Multiple
func TEntityList(dbCtx lib.DBContexter, where *TEntityParam) ([]*TEntity, error) {
	t := []*TEntity{}
	err := internal.QueryList(dbCtx, tEntityTableName, where, &t)
	if err == nil {
		return t, nil
	}
	if xerror.Cause(err) == internal.ErrRecordNotFound {
		return nil, nil
	}
	return nil, err
}

type TEntityParam struct {
	ID                *int64     `db:"id"`
	EntityID          *string    `db:"entity_id"`
	EntityIDs         []string   `db:"entity_id,in"`
	Name              *string    `db:"name"`
	Description       *string    `db:"description"`
	Type              *string    `db:"type"`
	ParentID          *string    `db:"parent_id"`
	AllowModels       *string    `db:"allow_models"`
	BlockModels       *string    `db:"block_models"`
	QuotaPlanID       *int64     `db:"quota_plan_id"`
	RateLimitPolicyID *int64     `db:"rate_limit_policy_id"`
	RouteRulesID      *int64     `db:"route_rules_id"`
	CreatedAt         *time.Time `db:"created_at"`
	UpdatedAt         *time.Time `db:"updated_at"`

	OrderBy *string `db:"_orderby"`
	Limit   []uint  `db:"_limit"`
}

// TEntityCount returns the number of rows matched by where, ignoring Limit and OrderBy.
func TEntityCount(dbCtx lib.DBContexter, where *TEntityParam) (int64, error) {
	var whereParam TEntityParam
	if where != nil {
		whereParam = *where
	}
	whereParam.Limit = nil
	whereParam.OrderBy = nil
	if len(whereParam.EntityIDs) == 0 {
		whereParam.EntityIDs = nil
	}
	whereMap := internal.Struct2Where(&whereParam)
	if len(whereMap) == 0 {
		whereMap = nil
	}

	build := internal.NewSelectBuilder(tEntityTableName, whereMap, []string{"count(*)"})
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

// TEntityCreate One/Multiple
func TEntityCreate(dbCtx lib.DBContexter, data ...*TEntityParam) (int64, error) {
	if len(data) == 1 {
		if data[0].CreatedAt == nil {
			data[0].CreatedAt = internal.PTimeNow()
		}
		return internal.Create(dbCtx, tEntityTableName, data[0])
	}

	list := make([]interface{}, len(data))
	for i, one := range data {
		if one.CreatedAt == nil {
			one.CreatedAt = internal.PTimeNow()
		}
		list[i] = one
	}

	return internal.Create(dbCtx, tEntityTableName, list...)
}

// TEntityUpdate Update One
func TEntityUpdate(dbCtx lib.DBContexter, val, where *TEntityParam) (int64, error) {
	return internal.Update(dbCtx, tEntityTableName, where, val)
}

// TEntityDelete Delete One/Multiple
func TEntityDelete(dbCtx lib.DBContexter, where *TEntityParam) (int64, error) {
	return internal.Delete(dbCtx, tEntityTableName, where)
}

// TEntityIDsByNameLike returns only entity_id values of entities whose name matches pattern (LIKE).
func TEntityIDsByNameLike(dbCtx lib.DBContexter, namePattern string) ([]string, error) {
	var rows []*TEntity
	if err := internal.QueryListMap(dbCtx, tEntityTableName,
		map[string]interface{}{"name like": namePattern}, []string{"entity_id"}, &rows); err != nil {
		if xerror.Cause(err) == internal.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	entityIDs := make([]string, 0, len(rows))
	for _, r := range rows {
		if r != nil {
			entityIDs = append(entityIDs, r.EntityID)
		}
	}
	return entityIDs, nil
}
