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

// Package target_affinity holds the singleton global configuration for AI
// route multi-target session affinity. The config is merged as the
// TargetAffinity top-level block of the exported ai_route.data (always
// exported, defaults when the table is empty) and consumed by the BFE
// mod_ai_route data plane.
package target_affinity

import (
	"context"
	"encoding/json"
	"time"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/shared"
)

const (
	// Documented defaults. Two-sided sync obligation: these constants must
	// stay identical to the BFE data plane defaults (bfe mod_ai_route
	// convertTargetAffinity / setDefaults on v1.11.0-dev).
	DefaultSessionKeyType     = "api_key"
	DefaultSessionKeyHeader   = ""
	DefaultSessionKeyFallback = "none"
	DefaultBindingTTLSeconds  = 600
	DefaultFailoverReselect   = true
)

// Row is the storage-level singleton affinity config row. Config carries the
// full JSON document.
type Row struct {
	ID        *int64
	Config    *string
	CreatedAt *time.Time
	UpdatedAt *time.Time
}

// TargetAffinityStorager defines storage operations for the singleton
// affinity config. Upsert is executed inside a transaction provided by
// itxn.TxnStorager.
type TargetAffinityStorager interface {
	// Get returns the config row, or (nil, nil) when the table is empty.
	Get(ctx context.Context) (*Row, error)
	// Upsert overwrites the singleton row (delete-all + insert).
	Upsert(ctx context.Context, row *Row) error
}

// defaultParam builds the param carrying the documented defaults, without
// timestamps (no row exists).
func defaultParam() *shared.TargetAffinityParam {
	return &shared.TargetAffinityParam{
		Enabled: lib.PBool(false),
		SessionKey: &shared.TargetAffinitySessionKeyParam{
			Type:       lib.PString(DefaultSessionKeyType),
			HeaderName: lib.PString(DefaultSessionKeyHeader),
			Fallback:   lib.PString(DefaultSessionKeyFallback),
		},
		BindingTTLSeconds: lib.PInt(DefaultBindingTTLSeconds),
		FailoverReselect:  lib.PBool(DefaultFailoverReselect),
	}
}

// rowFromShared converts the API-level config into the storage-level row,
// filling the documented defaults for omitted fields so the inserted row
// carries the full config.
func rowFromShared(param *shared.TargetAffinityParam) *Row {
	if param == nil {
		param = &shared.TargetAffinityParam{}
	}

	filled := fillDefaults(param)
	bs, _ := json.Marshal(filled)
	now := time.Now()
	return &Row{
		Config:    lib.PString(string(bs)),
		CreatedAt: &now,
		UpdatedAt: &now,
	}
}

// rowToShared converts a storage-level row into the API-level config. A nil
// row yields the documented defaults.
func rowToShared(row *Row) (*shared.TargetAffinityParam, error) {
	if row == nil || row.Config == nil || *row.Config == "" {
		return defaultParam(), nil
	}

	param := &shared.TargetAffinityParam{}
	if err := json.Unmarshal([]byte(*row.Config), param); err != nil {
		return nil, err
	}
	return fillDefaults(param), nil
}

// fillDefaults returns a copy of param with every nil field set to the
// documented default (including nested session_key fields).
func fillDefaults(param *shared.TargetAffinityParam) *shared.TargetAffinityParam {
	if param == nil {
		return defaultParam()
	}

	filled := &shared.TargetAffinityParam{
		Enabled:           param.Enabled,
		SessionKey:        param.SessionKey,
		BindingTTLSeconds: param.BindingTTLSeconds,
		FailoverReselect:  param.FailoverReselect,
	}

	if filled.Enabled == nil {
		filled.Enabled = lib.PBool(false)
	}
	if filled.BindingTTLSeconds == nil {
		filled.BindingTTLSeconds = lib.PInt(DefaultBindingTTLSeconds)
	}
	if filled.FailoverReselect == nil {
		filled.FailoverReselect = lib.PBool(DefaultFailoverReselect)
	}

	if filled.SessionKey == nil {
		filled.SessionKey = &shared.TargetAffinitySessionKeyParam{}
	}
	sk := &shared.TargetAffinitySessionKeyParam{
		Type:       filled.SessionKey.Type,
		HeaderName: filled.SessionKey.HeaderName,
		Fallback:   filled.SessionKey.Fallback,
	}
	if sk.Type == nil {
		sk.Type = lib.PString(DefaultSessionKeyType)
	}
	if sk.HeaderName == nil {
		sk.HeaderName = lib.PString(DefaultSessionKeyHeader)
	}
	if sk.Fallback == nil {
		sk.Fallback = lib.PString(DefaultSessionKeyFallback)
	}
	filled.SessionKey = sk

	return filled
}

// toMap builds the audit snapshot using the Open API lowercase vocabulary.
func toMap(param *shared.TargetAffinityParam) map[string]interface{} {
	if param == nil {
		return nil
	}
	filled := fillDefaults(param)
	m := map[string]interface{}{
		"enabled":             *filled.Enabled,
		"binding_ttl_seconds": *filled.BindingTTLSeconds,
		"failover_reselect":   *filled.FailoverReselect,
	}
	if filled.SessionKey != nil {
		m["session_key"] = map[string]interface{}{
			"type":        *filled.SessionKey.Type,
			"header_name": *filled.SessionKey.HeaderName,
			"fallback":    *filled.SessionKey.Fallback,
		}
	}
	return m
}
