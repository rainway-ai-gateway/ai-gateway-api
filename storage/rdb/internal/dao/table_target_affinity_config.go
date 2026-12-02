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
	"github.com/rainway-ai-gateway/ai-gateway-api/storage/rdb/internal/dao/internal"
)

const tTargetAffinityConfigTableName = "target_affinity_config"

type TTargetAffinityConfig struct {
	ID        int64     `db:"id"`
	Config    string    `db:"config"`
	CreatedAt time.Time `db:"created_at"`
	UpdatedAt time.Time `db:"updated_at"`
}

// TTargetAffinityConfigOne Query One
// return nil, nil if record not existed
func TTargetAffinityConfigOne(dbCtx lib.DBContexter, where *TTargetAffinityConfigParam) (*TTargetAffinityConfig, error) {
	t := &TTargetAffinityConfig{}
	err := internal.QueryOne(dbCtx, tTargetAffinityConfigTableName, where, t)
	if err == nil {
		return t, nil
	}
	if xerror.Cause(err) == internal.ErrRecordNotFound {
		return nil, nil
	}
	return nil, err
}

// TTargetAffinityConfigList Query Multiple
// return nil, nil if record not existed
func TTargetAffinityConfigList(dbCtx lib.DBContexter, where *TTargetAffinityConfigParam) ([]*TTargetAffinityConfig, error) {
	t := []*TTargetAffinityConfig{}
	err := internal.QueryList(dbCtx, tTargetAffinityConfigTableName, where, &t)
	if err == nil {
		return t, nil
	}
	if xerror.Cause(err) == internal.ErrRecordNotFound {
		return nil, nil
	}
	return nil, err
}

type TTargetAffinityConfigParam struct {
	ID        *int64     `db:"id"`
	Config    *string    `db:"config"`
	CreatedAt *time.Time `db:"created_at"`
	UpdatedAt *time.Time `db:"updated_at"`

	OrderBy *string `db:"_orderby"`
}

// TTargetAffinityConfigCreate One/Multiple
func TTargetAffinityConfigCreate(dbCtx lib.DBContexter, data ...*TTargetAffinityConfigParam) (int64, error) {
	if len(data) == 1 {
		if data[0].CreatedAt == nil {
			data[0].CreatedAt = internal.PTimeNow()
		}
		return internal.Create(dbCtx, tTargetAffinityConfigTableName, data[0])
	}

	list := make([]interface{}, len(data))
	for i, one := range data {
		if one.CreatedAt == nil {
			one.CreatedAt = internal.PTimeNow()
		}
		list[i] = one
	}

	return internal.Create(dbCtx, tTargetAffinityConfigTableName, list...)
}

// TTargetAffinityConfigUpdate Update One
func TTargetAffinityConfigUpdate(dbCtx lib.DBContexter, val, where *TTargetAffinityConfigParam) (int64, error) {
	return internal.Update(dbCtx, tTargetAffinityConfigTableName, where, val)
}

// TTargetAffinityConfigDelete Delete One/Multiple
func TTargetAffinityConfigDelete(dbCtx lib.DBContexter, where *TTargetAffinityConfigParam) (int64, error) {
	return internal.Delete(dbCtx, tTargetAffinityConfigTableName, where)
}

// TTargetAffinityConfigReplaceAll overwrites the singleton config row in one
// transaction bound dbCtx: delete-all + insert (the table is physically
// single-row; re-running it still ends with exactly one row).
func TTargetAffinityConfigReplaceAll(dbCtx lib.DBContexter, data ...*TTargetAffinityConfigParam) (int64, error) {
	if _, err := internal.Delete(dbCtx, tTargetAffinityConfigTableName, &TTargetAffinityConfigParam{}); err != nil {
		return 0, err
	}

	if len(data) == 0 {
		return 0, nil
	}

	return TTargetAffinityConfigCreate(dbCtx, data...)
}
