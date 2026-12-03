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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rainway-ai-gateway/ai-gateway-api/endpoints/openapi_v1/internal/testutil"
	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/shared"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/target_affinity"
	"github.com/rainway-ai-gateway/ai-gateway-api/stateful/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeStorager struct {
	row     *target_affinity.Row
	upErr   error
	upserts int
}

func (f *fakeStorager) Get(ctx context.Context) (*target_affinity.Row, error) {
	return f.row, nil
}

func (f *fakeStorager) Upsert(ctx context.Context, row *target_affinity.Row) error {
	f.upserts++
	if f.upErr != nil {
		return f.upErr
	}
	f.row = row
	return nil
}

func setupManager(storager target_affinity.TargetAffinityStorager) func() {
	old := container.TargetAffinityManager
	container.TargetAffinityManager = target_affinity.NewTargetAffinityManager(&testutil.FakeTxn{}, storager)
	return func() {
		container.TargetAffinityManager = old
	}
}

func TestTargetAffinityGetAction(t *testing.T) {
	t.Run("empty table returns documented defaults", func(t *testing.T) {
		defer setupManager(&fakeStorager{})()

		req := httptest.NewRequest(http.MethodGet, "/route-target-affinity", nil)
		data, err := TargetAffinityGetAction(req)
		require.NoError(t, err)

		bs, err := json.Marshal(data)
		require.NoError(t, err)
		assert.NotContains(t, string(bs), `"id"`)
		assert.NotContains(t, string(bs), `"created_at"`)
		assert.NotContains(t, string(bs), `"updated_at"`)

		result, ok := data.(*shared.TargetAffinityParam)
		require.True(t, ok)
		assert.False(t, *result.Enabled)
		assert.Equal(t, target_affinity.DefaultSessionKeyType, *result.SessionKey.Type)
		assert.Equal(t, target_affinity.DefaultBindingTTLSeconds, *result.BindingTTLSeconds)
		assert.True(t, *result.FailoverReselect)
	})

	t.Run("stored config returned", func(t *testing.T) {
		cfg := `{"enabled":true,"session_key":{"type":"header","header_name":"X-Session-Id","fallback":"api_key"},"binding_ttl_seconds":300,"failover_resellect":false,"failover_reselect":false}`
		store := &fakeStorager{row: &target_affinity.Row{Config: lib.PString(cfg)}}
		defer setupManager(store)()

		req := httptest.NewRequest(http.MethodGet, "/route-target-affinity", nil)
		data, err := TargetAffinityGetAction(req)
		require.NoError(t, err)

		result, ok := data.(*shared.TargetAffinityParam)
		require.True(t, ok)
		assert.True(t, *result.Enabled)
		assert.Equal(t, "header", *result.SessionKey.Type)
		assert.Equal(t, 300, *result.BindingTTLSeconds)
		assert.False(t, *result.FailoverReselect)
	})
}

func TestTargetAffinityUpdateAction(t *testing.T) {
	t.Run("full config upsert returns effective values", func(t *testing.T) {
		store := &fakeStorager{}
		defer setupManager(store)()

		body := `{"enabled":true,"session_key":{"type":"header","header_name":"X-Session-Id","fallback":"api_key"},"binding_ttl_seconds":120,"failover_reselect":false}`
		req := httptest.NewRequest(http.MethodPut, "/route-target-affinity", strings.NewReader(body))
		data, err := TargetAffinityUpdateAction(req)
		require.NoError(t, err)
		assert.Equal(t, 1, store.upserts)

		result, ok := data.(*shared.TargetAffinityParam)
		require.True(t, ok)
		assert.True(t, *result.Enabled)
		assert.Equal(t, "X-Session-Id", *result.SessionKey.HeaderName)
		assert.Equal(t, 120, *result.BindingTTLSeconds)
		assert.False(t, *result.FailoverReselect)
	})

	t.Run("empty body fills defaults", func(t *testing.T) {
		store := &fakeStorager{}
		defer setupManager(store)()

		req := httptest.NewRequest(http.MethodPut, "/route-target-affinity", strings.NewReader(`{}`))
		data, err := TargetAffinityUpdateAction(req)
		require.NoError(t, err)

		result, ok := data.(*shared.TargetAffinityParam)
		require.True(t, ok)
		assert.False(t, *result.Enabled)
		assert.Equal(t, target_affinity.DefaultBindingTTLSeconds, *result.BindingTTLSeconds)
		assert.True(t, *result.FailoverReselect)
	})

	t.Run("invalid ttl rejected and nothing stored", func(t *testing.T) {
		store := &fakeStorager{}
		defer setupManager(store)()

		body := `{"enabled":true,"binding_ttl_seconds":90000}`
		req := httptest.NewRequest(http.MethodPut, "/route-target-affinity", strings.NewReader(body))
		_, err := TargetAffinityUpdateAction(req)
		require.Error(t, err)
		assert.Equal(t, 0, store.upserts)
	})

	t.Run("header type without header name rejected", func(t *testing.T) {
		store := &fakeStorager{}
		defer setupManager(store)()

		body := `{"session_key":{"type":"header"}}`
		req := httptest.NewRequest(http.MethodPut, "/route-target-affinity", strings.NewReader(body))
		_, err := TargetAffinityUpdateAction(req)
		require.Error(t, err)
		assert.Equal(t, 0, store.upserts)
	})

	t.Run("illegal enum rejected", func(t *testing.T) {
		store := &fakeStorager{}
		defer setupManager(store)()

		body := `{"session_key":{"type":"foo"}}`
		req := httptest.NewRequest(http.MethodPut, "/route-target-affinity", strings.NewReader(body))
		_, err := TargetAffinityUpdateAction(req)
		require.Error(t, err)
		assert.Equal(t, 0, store.upserts)
	})
}
