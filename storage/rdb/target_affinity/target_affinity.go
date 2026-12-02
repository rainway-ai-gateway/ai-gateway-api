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

package target_affinity

import (
	"context"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/target_affinity"
	"github.com/rainway-ai-gateway/ai-gateway-api/storage/rdb/internal/dao"
)

// TargetAffinityStorager implements the singleton affinity config storage.
// The table is physically single-row: Get returns (nil, nil) when the table
// is empty (empty table means "use the documented defaults") and Upsert
// overwrites via delete-all + insert inside the caller-provided transaction.
type TargetAffinityStorager struct {
	dbCtxFactory lib.DBContextFactory
}

func NewTargetAffinityStorager(dbCtxFactory lib.DBContextFactory) *TargetAffinityStorager {
	return &TargetAffinityStorager{
		dbCtxFactory: dbCtxFactory,
	}
}

var _ target_affinity.TargetAffinityStorager = &TargetAffinityStorager{}

// Get returns the config row with the smallest id, or (nil, nil) when the
// table is empty.
func (s *TargetAffinityStorager) Get(ctx context.Context) (*target_affinity.Row, error) {
	dbCtx, err := s.dbCtxFactory(ctx)
	if err != nil {
		return nil, err
	}

	where := &dao.TTargetAffinityConfigParam{
		OrderBy: lib.PString("id ASC"),
	}
	list, err := dao.TTargetAffinityConfigList(dbCtx, where)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, nil
	}

	return targetAffinityDataToRow(list[0]), nil
}

// Upsert overwrites the singleton row (delete-all + insert). It must be
// called inside a transaction (itxn.TxnStorager).
func (s *TargetAffinityStorager) Upsert(ctx context.Context, row *target_affinity.Row) error {
	dbCtx, err := s.dbCtxFactory(ctx)
	if err != nil {
		return err
	}

	_, err = dao.TTargetAffinityConfigReplaceAll(dbCtx, targetAffinityRowToData(row))
	return err
}

func targetAffinityRowToData(row *target_affinity.Row) *dao.TTargetAffinityConfigParam {
	if row == nil {
		return nil
	}

	return &dao.TTargetAffinityConfigParam{
		ID:        row.ID,
		Config:    row.Config,
		CreatedAt: row.CreatedAt,
		UpdatedAt: row.UpdatedAt,
	}
}

func targetAffinityDataToRow(one *dao.TTargetAffinityConfig) *target_affinity.Row {
	if one == nil {
		return nil
	}

	return &target_affinity.Row{
		ID:        &one.ID,
		Config:    &one.Config,
		CreatedAt: &one.CreatedAt,
		UpdatedAt: &one.UpdatedAt,
	}
}
