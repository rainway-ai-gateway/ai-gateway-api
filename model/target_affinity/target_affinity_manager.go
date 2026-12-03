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

	"github.com/rainway-ai-gateway/ai-gateway-api/model/ioperlog"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/itxn"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/shared"
)

// TargetAffinityManager manages the singleton route target affinity config.
type TargetAffinityManager struct {
	txn      itxn.TxnStorager
	storager TargetAffinityStorager

	operationLogManager ioperlog.OperationLogRecorder
}

func NewTargetAffinityManager(txn itxn.TxnStorager, storager TargetAffinityStorager) *TargetAffinityManager {
	return &TargetAffinityManager{txn: txn, storager: storager}
}

func (m *TargetAffinityManager) SetOperationLogManager(manager ioperlog.OperationLogRecorder) {
	m.operationLogManager = manager
}

// Get returns the singleton affinity config. An empty table yields the
// documented defaults (enabled=false, type=api_key, ttl=600,
// failover_reselect=true), never 404.
func (m *TargetAffinityManager) Get(ctx context.Context) (*shared.TargetAffinityParam, error) {
	row, err := m.storager.Get(ctx)
	if err != nil {
		return nil, err
	}
	return rowToShared(row)
}

// Set upserts the singleton affinity config in a single transaction
// (delete-all + insert) and returns the re-read config (same shape as GET,
// defaults filled). The audit before snapshot falls back to the documented
// defaults when the table is empty.
func (m *TargetAffinityManager) Set(ctx context.Context, param *shared.TargetAffinityParam) (*shared.TargetAffinityParam, error) {
	if param == nil {
		param = &shared.TargetAffinityParam{}
	}

	before, _ := m.storager.Get(ctx)
	beforeParam, err := rowToShared(before)
	if err != nil {
		beforeParam = defaultParam()
	}
	beforeMap := toMap(beforeParam)

	row := rowFromShared(param)
	afterMap := toMap(fillDefaults(param))

	err = m.txn.AtomExecute(ctx, func(ctx context.Context) error {
		return m.storager.Upsert(ctx, row)
	})
	if err != nil {
		m.recordOperation(ctx, string(ioperlog.ActionUpdate), beforeMap, afterMap, err)
		return nil, err
	}

	after, err := m.Get(ctx)
	if err != nil {
		m.recordOperation(ctx, string(ioperlog.ActionUpdate), beforeMap, afterMap, err)
		return nil, err
	}

	m.recordOperation(ctx, string(ioperlog.ActionUpdate), beforeMap, toMap(after), nil)
	return after, nil
}
