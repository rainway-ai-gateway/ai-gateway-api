// Copyright(c) 2026 The Rainway AI Gateway (壬远AI网关) Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package target_affinity

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/ioperlog"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/shared"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeTxn is a no-op transaction storager: AtomExecute runs do directly.
type fakeTxn struct{}

func (f *fakeTxn) AtomExecute(ctx context.Context, do func(context.Context) error) error {
	return do(ctx)
}

type fakeStorager struct {
	row     *Row
	getErr  error
	upErr   error
	upserts int
}

func (f *fakeStorager) Get(ctx context.Context) (*Row, error) {
	return f.row, f.getErr
}

func (f *fakeStorager) Upsert(ctx context.Context, row *Row) error {
	f.upserts++
	if f.upErr != nil {
		return f.upErr
	}
	f.row = row
	return nil
}

type fakeOperationLogRecorder struct {
	entries []*ioperlog.OperationLogEntry
}

func (f *fakeOperationLogRecorder) Record(ctx context.Context, entry *ioperlog.OperationLogEntry) {
	f.entries = append(f.entries, entry)
}

func TestGet_EmptyTableReturnsDefaults(t *testing.T) {
	m := NewTargetAffinityManager(&fakeTxn{}, &fakeStorager{})

	got, err := m.Get(context.Background())
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.False(t, *got.Enabled)
	assert.Equal(t, DefaultSessionKeyType, *got.SessionKey.Type)
	assert.Equal(t, DefaultSessionKeyFallback, *got.SessionKey.Fallback)
	assert.Equal(t, DefaultBindingTTLSeconds, *got.BindingTTLSeconds)
	assert.True(t, *got.FailoverReselect)
}

func TestGet_StoredRowRoundTrip(t *testing.T) {
	cfg := `{"enabled":true,"session_key":{"type":"header","header_name":"X-Session-Id","fallback":"api_key"},"binding_ttl_seconds":120,"failover_reselect":false}`
	store := &fakeStorager{row: &Row{Config: lib.PString(cfg)}}
	m := NewTargetAffinityManager(&fakeTxn{}, store)

	got, err := m.Get(context.Background())
	require.NoError(t, err)
	assert.True(t, *got.Enabled)
	assert.Equal(t, "header", *got.SessionKey.Type)
	assert.Equal(t, "X-Session-Id", *got.SessionKey.HeaderName)
	assert.Equal(t, "api_key", *got.SessionKey.Fallback)
	assert.Equal(t, 120, *got.BindingTTLSeconds)
	assert.False(t, *got.FailoverReselect)
}

func TestGet_CorruptRowReturnsError(t *testing.T) {
	store := &fakeStorager{row: &Row{Config: lib.PString("{not-json")}}
	m := NewTargetAffinityManager(&fakeTxn{}, store)

	_, err := m.Get(context.Background())
	require.Error(t, err)
}

func TestSet_UpsertFillsDefaultsAndAudits(t *testing.T) {
	store := &fakeStorager{}
	recorder := &fakeOperationLogRecorder{}
	m := NewTargetAffinityManager(&fakeTxn{}, store)
	m.SetOperationLogManager(recorder)

	got, err := m.Set(context.Background(), &shared.TargetAffinityParam{
		Enabled: lib.PBool(true),
		SessionKey: &shared.TargetAffinitySessionKeyParam{
			Type:       lib.PString("header"),
			HeaderName: lib.PString("X-Session-Id"),
		},
	})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.True(t, *got.Enabled)
	// omitted fields filled with defaults
	assert.Equal(t, DefaultSessionKeyFallback, *got.SessionKey.Fallback)
	assert.Equal(t, DefaultBindingTTLSeconds, *got.BindingTTLSeconds)
	assert.True(t, *got.FailoverReselect)
	assert.Equal(t, 1, store.upserts)

	// stored row carries the filled JSON
	stored, err := m.Get(context.Background())
	require.NoError(t, err)
	assert.Equal(t, got, stored)

	// audit: exactly one success entry, resource fixed to global
	require.Len(t, recorder.entries, 1)
	entry := recorder.entries[0]
	assert.Equal(t, string(ioperlog.ResourceTypeTargetAffinity), entry.ResourceType)
	assert.Equal(t, "global", entry.ResourceID)
	assert.Equal(t, ioperlog.StatusSuccess, entry.Status)
}

func TestSet_UpsertErrorAuditsFailure(t *testing.T) {
	store := &fakeStorager{upErr: errors.New("db down")}
	recorder := &fakeOperationLogRecorder{}
	m := NewTargetAffinityManager(&fakeTxn{}, store)
	m.SetOperationLogManager(recorder)

	_, err := m.Set(context.Background(), &shared.TargetAffinityParam{})
	require.Error(t, err)
	require.Len(t, recorder.entries, 1)
	assert.Equal(t, ioperlog.StatusFailed, recorder.entries[0].Status)
}

func TestRecordSetFailure_AuditsWithoutTouchingStorage(t *testing.T) {
	store := &fakeStorager{}
	recorder := &fakeOperationLogRecorder{}
	m := NewTargetAffinityManager(&fakeTxn{}, store)
	m.SetOperationLogManager(recorder)

	m.RecordSetFailure(context.Background(), &shared.TargetAffinityParam{
		Enabled:           lib.PBool(true),
		BindingTTLSeconds: lib.PInt(90000),
	}, errors.New("invalid"))

	assert.Equal(t, 0, store.upserts)
	require.Len(t, recorder.entries, 1)
	entry := recorder.entries[0]
	assert.Equal(t, ioperlog.StatusFailed, entry.Status)
	assert.Contains(t, entry.ErrorMsg, "invalid")
}

func TestFillDefaults_NilParam(t *testing.T) {
	filled := fillDefaults(nil)
	require.NotNil(t, filled)
	assert.False(t, *filled.Enabled)
}

func TestRowSharedRoundTrip_JSONShape(t *testing.T) {
	// The stored JSON must use the OpenAPI snake_case vocabulary.
	row := rowFromShared(&shared.TargetAffinityParam{Enabled: lib.PBool(true)})
	require.NotNil(t, row.Config)
	var decoded map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(*row.Config), &decoded))
	assert.Contains(t, decoded, "enabled")
	assert.Contains(t, decoded, "session_key")
	assert.Contains(t, decoded, "binding_ttl_seconds")
	assert.Contains(t, decoded, "failover_reselect")
}
