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
	"time"

	"github.com/rainway-ai-gateway/ai-gateway-api/model/ioperlog"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/shared"
)

// targetAffinityResourceID identifies the singleton in operation logs (the
// config has no addressing field beyond the fixed resource id, same
// discipline as ai_cache_semantic_settings).
const targetAffinityResourceID = "global"

// RecordSetFailure records a failed update audit for a PUT rejected by
// parameter validation (4xx). It is called from the endpoint layer, which
// validation never passes through Set. The before snapshot is read from
// storage (defaults when the table is empty), so the audit never depends on
// the request body (issue #155 discipline).
func (m *TargetAffinityManager) RecordSetFailure(ctx context.Context, param *shared.TargetAffinityParam, validateErr error) {
	before, _ := m.storager.Get(ctx)
	beforeParam, err := rowToShared(before)
	if err != nil {
		beforeParam = defaultParam()
	}

	var after map[string]interface{}
	if param != nil {
		after = toMap(fillDefaults(param))
	}

	m.recordOperation(ctx, string(ioperlog.ActionUpdate), toMap(beforeParam), after, validateErr)
}

func (m *TargetAffinityManager) recordOperation(ctx context.Context, action string, before, after map[string]interface{}, err error) {
	if m.operationLogManager == nil {
		return
	}

	status := ioperlog.StatusSuccess
	errorMsg := ""
	if err != nil {
		status = ioperlog.StatusFailed
		errorMsg = ioperlog.TruncateErrorMessageDefault(err)
	}

	entry := &ioperlog.OperationLogEntry{
		Action:       action,
		ResourceType: string(ioperlog.ResourceTypeTargetAffinity),
		ResourceID:   targetAffinityResourceID,
		ResourceName: targetAffinityResourceID,
		Status:       status,
		ErrorMsg:     errorMsg,
		CreatedAt:    time.Now(),
	}

	entry.ChangeSummary = ioperlog.BuildChangeSummary(action, before, after)

	m.operationLogManager.Record(ctx, entry)
}
