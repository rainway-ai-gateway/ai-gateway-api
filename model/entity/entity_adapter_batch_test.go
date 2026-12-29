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

package entity

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEntityStoragerAdapter_FetchEntitiesByIDs(t *testing.T) {
	ctx := context.Background()

	t.Run("empty ids short circuits", func(t *testing.T) {
		inner := &fakeEntityStorager{
			listFn: func(ctx context.Context, filter *EntityFilter) ([]*EntityParam, error) {
				t.Fatal("FetchEntityList must not be called for empty ids")
				return nil, nil
			},
		}
		adapter := &entityStoragerAdapter{entityStorager: inner}
		got, err := adapter.FetchEntitiesByIDs(ctx, nil)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("batch maps by entity id and skips nil entities", func(t *testing.T) {
		inner := &fakeEntityStorager{
			listFn: func(ctx context.Context, filter *EntityFilter) ([]*EntityParam, error) {
				assert.Equal(t, []string{"e1", "e2"}, filter.EntityIDs)
				id1 := "e1"
				name := "one"
				typ := "tenant"
				return []*EntityParam{nil, {EntityID: &id1, Name: &name, Type: &typ}}, nil
			},
		}
		adapter := &entityStoragerAdapter{entityStorager: inner}
		got, err := adapter.FetchEntitiesByIDs(ctx, []string{"e1", "e2"})
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.NotNil(t, got["e1"])
		assert.Equal(t, "one", *got["e1"].Name)
		assert.Equal(t, "tenant", *got["e1"].Type)
	})

	t.Run("batch error propagated", func(t *testing.T) {
		boom := errors.New("entity list failed")
		inner := &fakeEntityStorager{
			listFn: func(ctx context.Context, filter *EntityFilter) ([]*EntityParam, error) {
				return nil, boom
			},
		}
		adapter := &entityStoragerAdapter{entityStorager: inner}
		_, err := adapter.FetchEntitiesByIDs(ctx, []string{"e1"})
		require.ErrorIs(t, err, boom)
	})
}
