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

	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	"github.com/rainway-ai-gateway/ai-gateway-api/stateful"
	"github.com/rainway-ai-gateway/ai-gateway-api/storage/rdb/internal/dao"
)

func keyLast4(plain string) string {
	if len(plain) >= 4 {
		return plain[len(plain)-4:]
	}
	return plain
}

// BackfillAPIKeySuffix populates empty key_suffix columns from decrypted plaintext keys
// in primary-key cursor batches. It runs synchronously before HTTP traffic is accepted.
func BackfillAPIKeySuffix(ctx context.Context, dbCtxFactory lib.DBContextFactory, batchSize int) (int64, error) {
	if batchSize <= 0 {
		batchSize = 200
	}
	dbCtx, err := dbCtxFactory(ctx)
	if err != nil {
		return 0, err
	}

	var lastInnerID int64
	var updated int64
	for {
		rows, err := dao.TAPIKeyListPendingKeySuffix(dbCtx, lastInnerID, uint(batchSize))
		if err != nil {
			return updated, fmt.Errorf("key_suffix backfill query failed (if key_suffix column is missing, run database/db_ddl_upgrade_key_suffix.sql before starting ai-gateway-api): %w", err)
		}
		if len(rows) == 0 {
			return updated, nil
		}
		for _, row := range rows {
			if row == nil {
				continue
			}
			lastInnerID = row.InnerID
			plain, err := stateful.DecryptIfEnabled(row.Key)
			if err != nil {
				return updated, fmt.Errorf("api_key %s: decrypt for key_suffix backfill: %w", row.ID, err)
			}
			suffix := keyLast4(plain)
			if suffix == "" {
				continue
			}
			if _, err := dao.TAPIKeyUpdate(dbCtx,
				&dao.TAPIKeyParam{KeySuffix: lib.PString(suffix)},
				&dao.TAPIKeyParam{InnerID: &row.InnerID}); err != nil {
				return updated, fmt.Errorf("api_key %s: update key_suffix: %w", row.ID, err)
			}
			updated++
		}
		if len(rows) < batchSize {
			return updated, nil
		}
	}
}
