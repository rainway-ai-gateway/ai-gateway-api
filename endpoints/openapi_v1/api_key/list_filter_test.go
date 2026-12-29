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

package api_key

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib/xmask"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/api_key"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/iauth"
	"github.com/rainway-ai-gateway/ai-gateway-api/stateful/container"
)

type listFilterCaptureStorager struct {
	api_key.APIKeyStorager
	list       []*api_key.APIKeyParam
	total      int64
	listCalls  int
	countCalls int
	gotListF   *api_key.APIKeyFilter
	gotCountF  *api_key.APIKeyFilter
}

func (s *listFilterCaptureStorager) FetchAPIKeyList(ctx context.Context, filter *api_key.APIKeyFilter) ([]*api_key.APIKeyParam, error) {
	s.listCalls++
	s.gotListF = filter
	return s.list, nil
}

func (s *listFilterCaptureStorager) CountAPIKeyList(ctx context.Context, filter *api_key.APIKeyFilter) (int64, error) {
	s.countCalls++
	s.gotCountF = filter
	return s.total, nil
}

func runListFilterAction(t *testing.T, query url.Values, readonly bool) (*APIKeyListResponse, *listFilterCaptureStorager, error) {
	t.Helper()
	st := &listFilterCaptureStorager{
		list: []*api_key.APIKeyParam{
			{ID: libString("ak-1"), Key: libString("ak-1234567890k3m7")},
		},
		total: 23,
	}
	cache := &listCountingQuotaCache{}
	oldMgr := container.APIKeyManager
	container.APIKeyManager = api_key.NewAPIKeyManager(listFakeTxn{}, st, nil, nil, nil, nil, cache)
	t.Cleanup(func() { container.APIKeyManager = oldMgr })

	target := "/open-api/v1/api-keys"
	if encoded := query.Encode(); encoded != "" {
		target += "?" + encoded
	}
	req := httptest.NewRequest("GET", target, nil)
	visitor := &iauth.Visitor{User: &iauth.User{Name: "admin", Admin: true}}
	if readonly {
		visitor = &iauth.Visitor{User: &iauth.User{Name: "viewer", Scopes: []string{iauth.ScopeSystemReadonly}}}
	}
	req = req.WithContext(iauth.NewVisitorContext(req.Context(), visitor))

	got, err := ListAction(req)
	if err != nil {
		return nil, st, err
	}
	resp, ok := got.(*APIKeyListResponse)
	require.True(t, ok)
	return resp, st, nil
}

func TestListAction_ServerFilterParamsPassThrough(t *testing.T) {
	q := url.Values{}
	q.Set("id", "proj")
	q.Set("description", "生产")
	q.Set("enabled", "true")
	q.Set("entity_id", "ent-1")
	q.Set("unlimited_quota", "false")
	q.Set("quota_plan_unlimited", "false")
	q.Set("rate_limit_policy_enabled", "true")
	q.Set("entity_name", "zhang")
	q.Set("sort_by", "create_time")
	q.Set("sort_order", "DESC")
	q.Set("page", "2")
	q.Set("page_size", "10")

	resp, st, err := runListFilterAction(t, q, false)
	require.NoError(t, err)
	require.Equal(t, 1, st.listCalls)
	require.Equal(t, 1, st.countCalls)
	assert.Equal(t, 23, resp.Pagination.Total)
	assert.Equal(t, 2, resp.Pagination.Page)

	f := st.gotListF
	require.NotNil(t, f)
	assert.Equal(t, st.gotListF, st.gotCountF, "list and count must receive identical filter")
	assert.Nil(t, f.ID, "ID must stay exact-only and not be overloaded by fuzzy id")
	require.NotNil(t, f.IDLike)
	assert.Equal(t, "proj", *f.IDLike)
	require.NotNil(t, f.DescriptionLike)
	assert.Equal(t, "生产", *f.DescriptionLike)
	require.NotNil(t, f.Enabled)
	assert.True(t, *f.Enabled)
	require.NotNil(t, f.EntityID)
	assert.Equal(t, "ent-1", *f.EntityID)
	require.NotNil(t, f.UnlimitedQuota)
	assert.False(t, *f.UnlimitedQuota)
	require.NotNil(t, f.QuotaPlanUnlimited)
	assert.False(t, *f.QuotaPlanUnlimited)
	require.NotNil(t, f.RateLimitPolicyEnabled)
	assert.True(t, *f.RateLimitPolicyEnabled)
	require.NotNil(t, f.EntityNameLike)
	assert.Equal(t, "zhang", *f.EntityNameLike)
	require.NotNil(t, f.SortBy)
	assert.Equal(t, "create_time", *f.SortBy)
	require.NotNil(t, f.SortOrder)
	assert.Equal(t, "desc", *f.SortOrder, "sort_order must be normalized to lowercase")
	require.NotNil(t, f.Page)
	assert.Equal(t, 2, *f.Page)
	require.NotNil(t, f.PageSize)
	assert.Equal(t, 10, *f.PageSize)
	require.NotNil(t, f.ProductName)
	assert.Equal(t, defaultProductName, *f.ProductName)

	raw, err := json.Marshal(resp)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"key_suffix"`, "response JSON must not expose storage helper column")

	// SortBy without sort_order defaults to asc; key and key_suffix exclusive validation tested separately.
	q2 := url.Values{}
	q2.Set("sort_by", "id")
	_, st2, err := runListFilterAction(t, q2, false)
	require.NoError(t, err)
	require.NotNil(t, st2.gotListF.SortBy)
	assert.Equal(t, "id", *st2.gotListF.SortBy)
	require.NotNil(t, st2.gotListF.SortOrder)
	assert.Equal(t, "asc", *st2.gotListF.SortOrder)

	// Full key maps to filter.Key (exact hash path in storage), not IDLike.
	q3 := url.Values{}
	q3.Set("key", "ak-full-value-123")
	_, st3, err := runListFilterAction(t, q3, false)
	require.NoError(t, err)
	require.NotNil(t, st3.gotListF.Key)
	assert.Equal(t, "ak-full-value-123", *st3.gotListF.Key)
	assert.Nil(t, st3.gotListF.IDLike)
	assert.Nil(t, st3.gotListF.SortBy, "absent sort_by must stay nil so DAO uses default inner_id order")

	// Empty string values are accepted and ignored by downstream filter mapping.
	q4 := url.Values{}
	for _, k := range []string{"id", "key", "key_suffix", "description", "entity_name"} {
		q4.Set(k, "")
	}
	_, st4, err := runListFilterAction(t, q4, false)
	require.NoError(t, err)
	assert.Equal(t, 1, st4.listCalls)
}

func TestListAction_KeySuffixValidationAndReadonlyMask(t *testing.T) {
	q := url.Values{}
	q.Set("key_suffix", "3m7p")
	resp, st, err := runListFilterAction(t, q, true)
	require.NoError(t, err)
	require.Len(t, resp.List, 1)
	assert.Equal(t, xmask.Secret("ak-1234567890k3m7"), *resp.List[0].Key)
	require.NotNil(t, st.gotListF.KeySuffix)
	assert.Equal(t, "3m7p", *st.gotListF.KeySuffix)
	assert.Equal(t, st.gotListF, st.gotCountF)
}

func TestListAction_ServerFilterInvalidParams422(t *testing.T) {
	cases := []struct {
		name   string
		params map[string]string
		wantIn string
	}{
		{"id too long", map[string]string{"id": strings.Repeat("a", 256)}, "id must be"},
		{"key too long", map[string]string{"key": strings.Repeat("k", 256)}, "key must be"},
		{"description too long", map[string]string{"description": strings.Repeat("d", 513)}, "description must be"},
		{"entity_name too long", map[string]string{"entity_name": strings.Repeat("e", 513)}, "entity_name must be"},
		{"suffix too short", map[string]string{"key_suffix": "abc"}, "key_suffix must be 4"},
		{"suffix too long", map[string]string{"key_suffix": "abcde"}, "key_suffix must be 4"},
		{"suffix internal space", map[string]string{"key_suffix": "a bc"}, "key_suffix must be 4"},
		{"suffix trailing space", map[string]string{"key_suffix": "abcd "}, "key_suffix must be 4"},
		{"suffix tab", map[string]string{"key_suffix": "ab\tc"}, "key_suffix must be 4"},
		{"suffix multibyte len mismatch", map[string]string{"key_suffix": "中文ab"}, "key_suffix must be 4"},
		{"key and suffix mutually exclusive", map[string]string{"key": "ak-full", "key_suffix": "3m7p"}, "key and key_suffix are mutually exclusive"},
		{"sort_by ciphertext column rejected", map[string]string{"sort_by": "api_key"}, "sort_by must be one of"},
		{"sort_by redis derived column rejected", map[string]string{"sort_by": "quota_plan_used"}, "sort_by must be one of"},
		{"sort_by assoc column rejected", map[string]string{"sort_by": "entity_name"}, "sort_by must be one of"},
		{"sort_by injection attempt rejected", map[string]string{"sort_by": "id desc; DROP TABLE api_keys--"}, "sort_by must be one of"},
		{"sort_order invalid", map[string]string{"sort_by": "id", "sort_order": "up"}, "sort_order must be asc or desc"},
		{"sort_order without sort_by", map[string]string{"sort_order": "desc"}, "sort_order requires sort_by"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := url.Values{}
			for k, v := range tc.params {
				q.Set(k, v)
			}
			resp, st, err := runListFilterAction(t, q, false)
			require.Error(t, err)
			assert.Nil(t, resp)
			assert.True(t, strings.HasPrefix(err.Error(), "PARAM:"), "expected PARAM error, got %v", err)
			assert.Contains(t, err.Error(), tc.wantIn)
			assert.Equal(t, 0, st.listCalls, "invalid params must not run list query")
			assert.Equal(t, 0, st.countCalls, "invalid params must not run count query")
		})
	}

	// Boundary valid values pass; key + empty key_suffix is not treated as conflict.
	valid := url.Values{}
	valid.Set("id", strings.Repeat("a", 255))
	valid.Set("description", strings.Repeat("中", 170)+"aa") // 510+2 = 512 bytes
	valid.Set("key", "ak-full-valid")
	valid.Set("key_suffix", "")
	_, st, err := runListFilterAction(t, valid, false)
	require.NoError(t, err)
	assert.Equal(t, 1, st.listCalls)

	descOver := url.Values{}
	descOver.Set("description", strings.Repeat("中", 171)) // 513 bytes > 512
	_, _, err = runListFilterAction(t, descOver, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "description must be")
}
