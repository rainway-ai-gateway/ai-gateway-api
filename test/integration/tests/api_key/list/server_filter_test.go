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

package api_key_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rainway-ai-gateway/ai-gateway-api/integration/testutil"
)

// sfEscape pre-escapes query values because testutil.Client.Get concatenates raw strings.
func sfEscape(params map[string]string) map[string]string {
	out := make(map[string]string, len(params))
	for k, v := range params {
		out[k] = url.QueryEscape(v)
	}
	return out
}

// sfWriteRetry absorbs known SQLite test-env write-lock contention (SQLITE_BUSY 500)
// on fixture mutations only. List GET assertions are never retried.
func sfWriteRetry(t *testing.T, fn func() (*testutil.APIResponse, error)) *testutil.APIResponse {
	t.Helper()
	var lastErr error
	var lastResp *testutil.APIResponse
	for attempt := 0; attempt < 8; attempt++ {
		resp, err := fn()
		lastErr, lastResp = err, resp
		if err == nil && resp != nil && resp.ErrNum != 500 {
			return resp
		}
		time.Sleep(100 * time.Millisecond)
	}
	if lastErr != nil {
		require.NoError(t, lastErr)
	}
	require.NotNil(t, lastResp)
	return lastResp
}

func sfPostOK(t *testing.T, cli *testutil.Client, path string, body interface{}) *testutil.APIResponse {
	t.Helper()
	resp := sfWriteRetry(t, func() (*testutil.APIResponse, error) { return cli.Post(path, body) })
	require.Equal(t, 200, resp.ErrNum, "POST %s failed: %s", path, resp.ErrMsg)
	return resp
}

func sfListOK(t *testing.T, cli *testutil.Client, params map[string]string) ([]map[string]interface{}, int, map[string]interface{}) {
	t.Helper()
	resp, err := cli.Get("/open-api/v1/api-keys", sfEscape(params))
	require.NoError(t, err)
	require.Equal(t, 200, resp.ErrNum, "list failed: %s", resp.ErrMsg)
	var data map[string]interface{}
	require.NoError(t, json.Unmarshal(resp.Data, &data))
	require.Contains(t, data, "list")
	require.Contains(t, data, "pagination")
	rawList, ok := data["list"].([]interface{})
	require.True(t, ok, "list must be a JSON array, got %T", data["list"])
	pagination, ok := data["pagination"].(map[string]interface{})
	require.True(t, ok, "pagination must be an object")

	list := make([]map[string]interface{}, 0, len(rawList))
	for _, item := range rawList {
		m, ok := item.(map[string]interface{})
		require.True(t, ok)
		list = append(list, m)
	}
	total := int(pagination["total"].(float64))
	return list, total, pagination
}

func sfIDs(list []map[string]interface{}) []string {
	out := make([]string, 0, len(list))
	for _, m := range list {
		id, _ := m["id"].(string)
		out = append(out, id)
	}
	return out
}

type sfEntityFixture struct {
	cli      *testutil.Client
	typeName string
	entID    string
	keyIDs   []string
}

func sfNewEntityFixture(t *testing.T, cli *testutil.Client, entName string) *sfEntityFixture {
	t.Helper()
	typeName := testutil.UniqueEntityTypeName()
	sfPostOK(t, cli, "/open-api/v1/entity-types", map[string]interface{}{
		"type_name": typeName, "description": "issue #341 filter fixture type", "level": 1,
	})
	resp := sfPostOK(t, cli, "/open-api/v1/entities", map[string]interface{}{
		"name": entName, "type": typeName,
	})
	f := &sfEntityFixture{cli: cli, typeName: typeName, entID: mustDataString(t, resp, "id")}
	t.Cleanup(func() {
		for _, id := range f.keyIDs {
			for attempt := 0; attempt < 5; attempt++ {
				resp, err := f.cli.Delete("/open-api/v1/api-keys/" + id)
				if err == nil && (resp.ErrNum == 200 || resp.ErrNum == 404) {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		_, _ = f.cli.Delete("/open-api/v1/entities/" + f.entID)
		_, _ = f.cli.Delete("/open-api/v1/entity-types/" + f.typeName)
	})
	return f
}

func (f *sfEntityFixture) addKey(t *testing.T, body map[string]interface{}) (string, string) {
	t.Helper()
	if _, ok := body["description"]; !ok {
		body["description"] = testutil.UniqueAPIKeyDesc()
	}
	if _, ok := body["entity_id"]; !ok && f.entID != "" {
		body["entity_id"] = f.entID
	}
	resp := sfPostOK(t, f.cli, "/open-api/v1/api-keys", body)
	id := mustDataString(t, resp, "id")
	f.keyIDs = append(f.keyIDs, id)
	keyVal, _ := body["key"].(string)
	if s, ok := f.mustDataOptional(resp, "key"); ok && s != "" {
		keyVal = s
	}
	return id, keyVal
}

func (f *sfEntityFixture) mustDataOptional(resp *testutil.APIResponse, field string) (string, bool) {
	v, err := testutil.GetDataField(resp, field)
	if err != nil || v == nil {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

func sfSnapshot(list []map[string]interface{}) map[string]map[string]interface{} {
	out := make(map[string]map[string]interface{}, len(list))
	for _, m := range list {
		id, _ := m["id"].(string)
		out[id] = map[string]interface{}{
			"id":          m["id"],
			"description": m["description"],
			"enabled":     m["enabled"],
			"key":         m["key"],
			"update_time": m["update_time"],
		}
	}
	return out
}

func sfExpectedMask(plain string) string {
	n := len(plain)
	switch {
	case n <= 4:
		return "********"
	case n <= 8:
		return plain[:2] + "****" + plain[n-2:]
	default:
		return plain[:4] + "********" + plain[n-4:]
	}
}

func TestAPIKeyListServerFilter(t *testing.T) {
	cli := &testutil.Client{
		BaseURL:    strings.TrimRight(sm.ServerURL, "/"),
		HTTPClient: &http.Client{Timeout: 20 * time.Second},
	}

	t.Run("AK-2-014 id/description 跨页模糊与 total 口径", func(t *testing.T) {
		f := sfNewEntityFixture(t, cli, testutil.UniqueEntityName())
		entID := f.entID
		ids := make([]string, 25)
		enabledFlags := make([]bool, 25)
		for i := 0; i < 25; i++ {
			desc := fmt.Sprintf("普通组-%02d", i)
			en := i%2 == 0
			if i >= 20 {
				desc = "特殊标记Desc-专属"
				en = true
			}
			id, _ := f.addKey(t, map[string]interface{}{"description": desc, "enabled": en, "entity_id": entID})
			ids[i] = id
			enabledFlags[i] = en
		}

		// Special marker items sit at positions 21..25 in default order: page-1-only filtering would return 0.
		list, total, pg := sfListOK(t, cli, map[string]string{"entity_id": entID, "description": "特殊标记"})
		assert.Equal(t, 5, total)
		assert.Equal(t, 1, int(pg["page"].(float64)))
		assert.Equal(t, 20, int(pg["page_size"].(float64)))
		assert.Equal(t, 5, len(list))
		assert.ElementsMatch(t, ids[20:25], sfIDs(list))
		for _, m := range list {
			assert.Contains(t, m["description"], "特殊标记")
			_, hasSuffixCol := m["key_suffix"]
			assert.False(t, hasSuffixCol)
		}

		// Page 2 beyond matches: total still 5, list empty array.
		list, total, pg = sfListOK(t, cli, map[string]string{"entity_id": entID, "description": "特殊标记", "page": "2", "page_size": "20"})
		assert.Equal(t, 5, total)
		assert.Empty(t, list)
		assert.Equal(t, 2, int(pg["page"].(float64)))

		// Fuzzy id substring from a real id.
		idSub := ids[20][len(ids[20])-4:]
		expectedByID := []string{}
		for _, id := range ids {
			if strings.Contains(id, idSub) {
				expectedByID = append(expectedByID, id)
			}
		}
		list, total, _ = sfListOK(t, cli, map[string]string{"entity_id": entID, "id": idSub, "page_size": "50"})
		assert.Equal(t, len(expectedByID), total)
		assert.ElementsMatch(t, expectedByID, sfIDs(list))

		// AND combination paging: enabled=true AND description contains 普通组 -> 10 items.
		p1, t1, _ := sfListOK(t, cli, map[string]string{"entity_id": entID, "description": "普通组", "enabled": "true", "page_size": "6", "page": "1"})
		p2, t2, _ := sfListOK(t, cli, map[string]string{"entity_id": entID, "description": "普通组", "enabled": "true", "page_size": "6", "page": "2"})
		assert.Equal(t, 10, t1)
		assert.Equal(t, 10, t2)
		assert.Len(t, p1, 6)
		assert.Len(t, p2, 4)
		merged := append(sfIDs(p1), sfIDs(p2)...)
		expectedEnabled := []string{}
		for i := 0; i < 20; i++ {
			if enabledFlags[i] {
				expectedEnabled = append(expectedEnabled, ids[i])
			}
		}
		assert.ElementsMatch(t, expectedEnabled, merged)

		// Empty string params ignored.
		_, total, _ = sfListOK(t, cli, map[string]string{"entity_id": entID, "description": "", "id": "", "page_size": "30"})
		assert.Equal(t, 25, total)
	})

	t.Run("AK-2-015 完整 key 精确匹配与片段/通配/空串边界", func(t *testing.T) {
		f := sfNewEntityFixture(t, cli, testutil.UniqueEntityName())
		runID := strings.ToLower(testutil.RandomString(6))
		keyA := "ak-imp-" + runID + "-alpha"
		keyB := "ak-imp-" + runID + "-bravo"
		keyC := "ak-imp-" + runID + "-charlie"
		idA, _ := f.addKey(t, map[string]interface{}{"key": keyA})
		f.addKey(t, map[string]interface{}{"key": keyB})
		f.addKey(t, map[string]interface{}{"key": keyC})
		entID := f.entID

		list, total, _ := sfListOK(t, cli, map[string]string{"entity_id": entID, "key": keyA})
		assert.Equal(t, 1, total)
		require.Len(t, list, 1)
		assert.Equal(t, idA, list[0]["id"])
		assert.Equal(t, keyA, list[0]["key"])
		_, hasSuffixCol := list[0]["key_suffix"]
		assert.False(t, hasSuffixCol)

		_, total, _ = sfListOK(t, cli, map[string]string{"entity_id": entID, "key": keyA[:len(keyA)/2]})
		assert.Equal(t, 0, total)

		_, total, _ = sfListOK(t, cli, map[string]string{"entity_id": entID, "key": ""})
		assert.Equal(t, 3, total)

		_, total, _ = sfListOK(t, cli, map[string]string{"entity_id": entID, "key": keyA[:8] + "%%%%%%%%"})
		assert.Equal(t, 0, total)

		list, total, _ = sfListOK(t, cli, map[string]string{"entity_id": entID, "key": "ak-nonexistent-000000"})
		assert.Equal(t, 0, total)
		assert.NotNil(t, list)
		assert.Len(t, list, 0)
	})

	t.Run("AK-2-016 key_suffix 多候选分页、组合与 PATCH 保留尾号", func(t *testing.T) {
		f := sfNewEntityFixture(t, cli, testutil.UniqueEntityName())
		runID := strings.ToLower(testutil.RandomString(6))
		id1, k1 := f.addKey(t, map[string]interface{}{"key": "ak-suf-a-" + runID + "-zz41", "description": "尾号组A1"})
		id2, _ := f.addKey(t, map[string]interface{}{"key": "ak-suf-b-" + runID + "-zz41", "description": "尾号组A2"})
		id3, _ := f.addKey(t, map[string]interface{}{"key": "ak-suf-c-" + runID + "-ww99", "description": "尾号组B"})
		id4, _ := f.addKey(t, map[string]interface{}{"key": "ak-suf-d-" + runID + "-zz41", "description": "其他分组描述"})
		entID := f.entID

		db := testutil.OpenDB(t, sm)
		rows, err := db.Query(`SELECT id, key_suffix FROM api_keys WHERE id IN (?, ?, ?, ?)`, id1, id2, id3, id4)
		require.NoError(t, err)
		gotSuffixByID := map[string]string{}
		for rows.Next() {
			var id, suf string
			require.NoError(t, rows.Scan(&id, &suf))
			gotSuffixByID[id] = suf
		}
		require.NoError(t, rows.Close())
		require.NoError(t, db.Close(), "close direct SQLite handle before subsequent HTTP writes to avoid SQLITE_BUSY")
		assert.Equal(t, map[string]string{id1: "zz41", id2: "zz41", id3: "ww99", id4: "zz41"}, gotSuffixByID)

		list, total, _ := sfListOK(t, cli, map[string]string{"entity_id": entID, "key_suffix": "zz41", "page_size": "20"})
		assert.Equal(t, 3, total)
		assert.ElementsMatch(t, []string{id1, id2, id4}, sfIDs(list))
		for _, m := range list {
			assert.True(t, strings.HasSuffix(m["key"].(string), "zz41"))
			_, ok := m["key_suffix"]
			assert.False(t, ok)
		}
		p1, t1, _ := sfListOK(t, cli, map[string]string{"entity_id": entID, "key_suffix": "zz41", "page_size": "2", "page": "1"})
		p2, t2, _ := sfListOK(t, cli, map[string]string{"entity_id": entID, "key_suffix": "zz41", "page_size": "2", "page": "2"})
		assert.Equal(t, 3, t1)
		assert.Equal(t, 3, t2)
		assert.Len(t, p1, 2)
		assert.Len(t, p2, 1)
		assert.ElementsMatch(t, []string{id1, id2, id4}, append(sfIDs(p1), sfIDs(p2)...))

		// AND with description: K1 and K2 contain "尾号组", K4 does not.
		listAnd, totalAnd, _ := sfListOK(t, cli, map[string]string{"entity_id": entID, "key_suffix": "zz41", "description": "尾号组"})
		assert.Equal(t, 2, totalAnd)
		assert.ElementsMatch(t, []string{id1, id2}, sfIDs(listAnd))

		// PATCH only description must preserve key_suffix and plaintext key.
		patchResp := sfWriteRetry(t, func() (*testutil.APIResponse, error) {
			return cli.Patch("/open-api/v1/api-keys/"+id1, map[string]interface{}{"description": "尾号组A1-已改"})
		})
		require.Equal(t, 200, patchResp.ErrNum, patchResp.ErrMsg)
		list, total, _ = sfListOK(t, cli, map[string]string{"entity_id": entID, "key_suffix": "zz41", "description": "已改"})
		assert.Equal(t, 1, total)
		require.Len(t, list, 1)
		assert.Equal(t, k1, list[0]["key"])

		detailResp, err := cli.Get("/open-api/v1/api-keys/" + id1)
		require.NoError(t, err)
		require.Equal(t, 200, detailResp.ErrNum)
		assert.Equal(t, k1, mustDataString(t, detailResp, "key"))

		list, total, _ = sfListOK(t, cli, map[string]string{"entity_id": entID, "key_suffix": "ww99"})
		assert.Equal(t, 1, total)
		assert.Equal(t, id3, list[0]["id"])
	})

	t.Run("AK-2-017 只读角色 key_suffix 与 key 掩码边界", func(t *testing.T) {
		f := sfNewEntityFixture(t, cli, testutil.UniqueEntityName())
		runID := strings.ToLower(testutil.RandomString(6))
		plain1 := "ak-ro-a-" + runID + "-rw77"
		plain2 := "ak-ro-b-" + runID + "-rw77"
		f.addKey(t, map[string]interface{}{"key": plain1})
		f.addKey(t, map[string]interface{}{"key": plain2})
		entID := f.entID

		userName := testutil.UniqueUserName()
		password := "password@123"
		sfPostOK(t, cli, "/open-api/v1/auth/users", map[string]interface{}{
			"user_name": userName, "password": password, "role": "system_admin_readonly",
		})
		t.Cleanup(func() {
			_, _ = cli.Delete("/open-api/v1/auth/users/" + url.PathEscape(userName))
		})

		loginResp := sfPostOK(t, cli, "/open-api/v1/auth/session-keys", map[string]interface{}{
			"user_name": userName, "password": password,
		})
		sessionKey := mustDataString(t, loginResp, "session_key")

		roCli := &testutil.Client{
			BaseURL:    cli.BaseURL,
			HTTPClient: &http.Client{Timeout: 20 * time.Second},
			Headers:    map[string]string{"Authorization": "Session " + sessionKey},
		}

		adminList, adminTotal, _ := sfListOK(t, cli, map[string]string{"entity_id": entID, "key_suffix": "rw77"})
		roList, roTotal, _ := sfListOK(t, roCli, map[string]string{"entity_id": entID, "key_suffix": "rw77"})
		assert.Equal(t, 2, adminTotal)
		assert.Equal(t, 2, roTotal)
		assert.ElementsMatch(t, sfIDs(adminList), sfIDs(roList))
		for _, m := range roList {
			k := m["key"].(string)
			assert.True(t, strings.HasSuffix(k, "rw77"))
			assert.NotEqual(t, plain1, k)
			assert.NotEqual(t, plain2, k)
			_, ok := m["key_suffix"]
			assert.False(t, ok)
		}
		maskSet := []string{sfExpectedMask(plain1), sfExpectedMask(plain2)}
		gotMasks := []string{roList[0]["key"].(string), roList[1]["key"].(string)}
		assert.ElementsMatch(t, maskSet, gotMasks)
		rawRO, _ := json.Marshal(roList)
		assert.NotContains(t, string(rawRO), plain1)
		assert.NotContains(t, string(rawRO), plain2)

		maskedVal := roList[0]["key"].(string)
		_, total, _ := sfListOK(t, roCli, map[string]string{"entity_id": entID, "key": maskedVal})
		assert.Equal(t, 0, total, "searching by masked display string must return 0")

		listByPlain, total, _ := sfListOK(t, roCli, map[string]string{"entity_id": entID, "key": plain1})
		assert.Equal(t, 1, total)
		require.Len(t, listByPlain, 1)
		assert.Equal(t, sfExpectedMask(plain1), listByPlain[0]["key"])

		page1, total, pg := sfListOK(t, roCli, map[string]string{"entity_id": entID, "key_suffix": "rw77", "page": "1", "page_size": "1"})
		assert.Equal(t, 2, total)
		assert.Len(t, page1, 1)
		assert.Equal(t, 1, int(pg["page_size"].(float64)))
	})

	t.Run("AK-2-018 422 矩阵、防明文泄漏与回读零变更", func(t *testing.T) {
		f := sfNewEntityFixture(t, cli, testutil.UniqueEntityName())
		for i := 0; i < 3; i++ {
			f.addKey(t, map[string]interface{}{"key": fmt.Sprintf("ak-neg-%s-%d", strings.ToLower(testutil.RandomString(6)), i), "description": fmt.Sprintf("基线-%d", i)})
		}
		entID := f.entID
		baseParams := map[string]string{"entity_id": entID, "page_size": "50"}
		baseList, baseTotal, _ := sfListOK(t, cli, baseParams)
		baseSnap := sfSnapshot(baseList)
		require.Len(t, baseSnap, 3)

		type negCase struct {
			name   string
			params map[string]string
			wantIn string
		}
		negCases := []negCase{
			{"id 256B", map[string]string{"id": strings.Repeat("a", 256)}, "id"},
			{"key 256B", map[string]string{"key": strings.Repeat("K", 256)}, "key"},
			{"description 513B", map[string]string{"description": strings.Repeat("中", 171)}, "description"},
			{"entity_name 513B", map[string]string{"entity_name": strings.Repeat("中", 171)}, "entity_name"},
			{"suffix 3B", map[string]string{"key_suffix": "abc"}, "key_suffix"},
			{"suffix 5B", map[string]string{"key_suffix": "abcde"}, "key_suffix"},
			{"suffix inner space", map[string]string{"key_suffix": "a bc"}, "key_suffix"},
			{"suffix trailing space", map[string]string{"key_suffix": "abcd "}, "key_suffix"},
			{"suffix tab", map[string]string{"key_suffix": "ab\tc"}, "key_suffix"},
			{"suffix multibyte", map[string]string{"key_suffix": "中文ab"}, "key_suffix"},
			{"key+suffix conflict", map[string]string{"key": "ak-full-valid", "key_suffix": "3m7p"}, "mutually exclusive"},
			{"sort_by api_key", map[string]string{"sort_by": "api_key"}, "sort_by"},
			{"sort_by key", map[string]string{"sort_by": "key"}, "sort_by"},
			{"sort_by key_suffix", map[string]string{"sort_by": "key_suffix"}, "sort_by"},
			{"sort_by quota_plan_used", map[string]string{"sort_by": "quota_plan_used"}, "sort_by"},
			{"sort_by quota_plan_unlimited", map[string]string{"sort_by": "quota_plan_unlimited"}, "sort_by"},
			{"sort_by rate_limit_policy_enabled", map[string]string{"sort_by": "rate_limit_policy_enabled"}, "sort_by"},
			{"sort_by entity_name", map[string]string{"sort_by": "entity_name"}, "sort_by"},
			{"sort_by injection", map[string]string{"sort_by": "id desc; DROP TABLE api_keys--"}, "sort_by"},
			{"sort_order up", map[string]string{"sort_by": "id", "sort_order": "up"}, "sort_order"},
			{"sort_order space", map[string]string{"sort_by": "id", "sort_order": "asc desc"}, "sort_order"},
			{"sort_order without sort_by", map[string]string{"sort_order": "desc"}, "sort_order"},
		}
		for _, nc := range negCases {
			params := map[string]string{"entity_id": entID}
			for k, v := range nc.params {
				params[k] = v
			}
			resp, err := cli.Get("/open-api/v1/api-keys", sfEscape(params))
			require.NoError(t, err, nc.name)
			require.Equal(t, 422, resp.ErrNum, "case %s expected 422, got %d: %s", nc.name, resp.ErrNum, resp.ErrMsg)
			assert.Contains(t, resp.ErrMsg, nc.wantIn, "case %s ErrMsg attribution", nc.name)
			if nc.name == "key 256B" {
				assert.NotContains(t, resp.ErrMsg, strings.Repeat("K", 40), "ErrMsg must not echo plaintext key input")
			}

			// Immediate read-back zero change.
			afterList, afterTotal, _ := sfListOK(t, cli, baseParams)
			assert.Equal(t, baseTotal, afterTotal, "read-back total changed after 422 %s", nc.name)
			assert.Equal(t, baseSnap, sfSnapshot(afterList), "read-back items changed after 422 %s", nc.name)
		}

		// Positive boundaries / non-over-rejection checks.
		posCases := []map[string]string{
			{"entity_id": entID, "id": strings.Repeat("a", 255)},
			{"entity_id": entID, "description": strings.Repeat("中", 170) + "aa"},
			{"entity_id": entID, "key_suffix": ""},
			{"entity_id": entID, "key": "ak-full-valid", "key_suffix": ""},
			{"entity_id": entID, "key_suffix": "-_x1"},
			{"entity_id": entID, "sort_by": "id", "sort_order": "ASC"},
			{"entity_id": entID, "sort_by": "description"},
			{"entity_id": entID, "sort_by": "enabled"},
			{"entity_id": entID, "sort_by": "create_time", "sort_order": "DESC"},
		}
		for _, p := range posCases {
			_, _, _ = sfListOK(t, cli, p)
		}
		_, totalEmptySuffix, _ := sfListOK(t, cli, map[string]string{"entity_id": entID, "key_suffix": ""})
		assert.Equal(t, 3, totalEmptySuffix)
	})

	t.Run("AK-2-019 关联筛选与 NULL 外键、参数区分", func(t *testing.T) {
		runID := strings.ToLower(testutil.RandomString(6))
		nameFragA := "alphateam" + runID
		fA := sfNewEntityFixture(t, cli, "tailfilter"+nameFragA)
		fB := sfNewEntityFixture(t, cli, "otherteam"+runID)

		tpmRules := map[string]interface{}{
			"enabled": true,
			"rules": map[string]interface{}{
				"tpm": []interface{}{map[string]interface{}{"name": "tpm_1", "model": "*", "window_minutes": 1, "max_tokens": 1000, "step_minutes": 1}},
				"rpm": []interface{}{},
			},
		}
		descFrag := "关联矩阵组" + runID
		baseBody := func(desc string) map[string]interface{} {
			return map[string]interface{}{"description": desc + " " + descFrag}
		}

		mk := func(f *sfEntityFixture, body map[string]interface{}) string {
			id, _ := f.addKey(t, body)
			return id
		}

		// K1: Key-level unlimited_quota=true, plan unlimited=false, policy enabled=true, entA
		b1 := baseBody("k1")
		b1["unlimited_quota"] = true
		b1["quota_plan"] = map[string]interface{}{"unlimited": false, "quota": 100000, "unit": "total_token", "reset_period": "never"}
		b1["rate_limit_policy"] = tpmRules
		id1 := mk(fA, b1)

		// K2: plan unlimited=true, policy enabled=true initially (later set to 0 via DB), entB
		b2 := baseBody("k2")
		b2["quota_plan"] = map[string]interface{}{"unlimited": true, "quota": 100000, "unit": "total_token", "reset_period": "never"}
		b2["rate_limit_policy"] = tpmRules
		id2 := mk(fB, b2)

		// K3: unmounted, will set plan & policy FK to NULL
		id3 := mk(fA, baseBody("k3")) // temp mount to fA, then unmount via SQL
		// K4: non-unlimited plan kept, policy FK set NULL, unmounted
		b4 := baseBody("k4")
		b4["quota_plan"] = map[string]interface{}{"unlimited": false, "quota": 100000, "unit": "total_token", "reset_period": "never"}
		id4 := mk(fA, b4) // temp mount to fA, then unmount via SQL
		// K5: plan NULL, policy NULL, mounted entA
		b5 := baseBody("k5")
		b5["quota_plan"] = map[string]interface{}{"unlimited": false, "quota": 100000, "unit": "total_token", "reset_period": "never"}
		b5["rate_limit_policy"] = tpmRules
		id5 := mk(fA, b5)

		db := testutil.OpenDB(t, sm)
		execOne := func(query string, args ...interface{}) {
			res, err := db.Exec(query, args...)
			require.NoError(t, err)
			n, err := res.RowsAffected()
			require.NoError(t, err)
			require.Equal(t, int64(1), n, "fixture UPDATE affected rows != 1: %s", query)
		}
		// Unmount K3, K4 and null their FKs; K5 null its plan & policy FK while keeping entA.
		execOne(`UPDATE api_keys SET quota_plan_id=NULL, rate_limit_policy_id=NULL, entity_id=NULL WHERE id = ?`, id3)
		execOne(`UPDATE api_keys SET rate_limit_policy_id=NULL, entity_id=NULL WHERE id = ?`, id4)
		execOne(`UPDATE api_keys SET quota_plan_id=NULL, rate_limit_policy_id=NULL WHERE id = ?`, id5)
		execOne(`UPDATE rate_limit_policies SET enabled=0 WHERE id = (SELECT rate_limit_policy_id FROM api_keys WHERE id = ?)`, id2)

		// Verify fixture preconditions in DB directly.
		checkRow := func(id string, wantPlanNull, wantPolNull bool) {
			var pID, rID interface{}
			require.NoError(t, db.QueryRow(`SELECT quota_plan_id, rate_limit_policy_id FROM api_keys WHERE id = ?`, id).Scan(&pID, &rID))
			assert.Equal(t, wantPlanNull, pID == nil, "plan null mismatch for %s (got %v)", id, pID)
			assert.Equal(t, wantPolNull, rID == nil, "policy null mismatch for %s (got %v)", id, rID)
		}
		checkRow(id1, false, false)
		checkRow(id2, false, false)
		checkRow(id3, true, true)
		checkRow(id4, false, true)
		checkRow(id5, true, true)
		require.NoError(t, db.Close(), "close direct SQLite handle before HTTP requests")

		baseQ := map[string]string{"description": descFrag, "page_size": "100"}
		runFilter := func(extra map[string]string) []string {
			q := map[string]string{}
			for k, v := range baseQ {
				q[k] = v
			}
			for k, v := range extra {
				q[k] = v
			}
			list, total, _ := sfListOK(t, cli, q)
			assert.Equal(t, len(list), total, "total must equal matched list length in single page for %v", extra)
			return sfIDs(list)
		}

		assert.ElementsMatch(t, []string{id2}, runFilter(map[string]string{"quota_plan_unlimited": "true"}), "quota_plan_unlimited=true must not hit key-level unlimited_quota")
		assert.ElementsMatch(t, []string{id1, id3, id4, id5}, runFilter(map[string]string{"quota_plan_unlimited": "false"}))
		assert.ElementsMatch(t, []string{id1}, runFilter(map[string]string{"unlimited_quota": "true"}))
		assert.ElementsMatch(t, []string{id1}, runFilter(map[string]string{"rate_limit_policy_enabled": "true"}))
		assert.ElementsMatch(t, []string{id2, id3, id4, id5}, runFilter(map[string]string{"rate_limit_policy_enabled": "false"}))
		assert.ElementsMatch(t, []string{id1, id5}, runFilter(map[string]string{"entity_name": nameFragA}), "entity_name must exclude unmounted rows even in description pool")
		assert.ElementsMatch(t, []string{id5}, runFilter(map[string]string{
			"entity_name": nameFragA, "quota_plan_unlimited": "false", "rate_limit_policy_enabled": "false",
		}))
		assert.ElementsMatch(t, []string{}, runFilter(map[string]string{"entity_name": "不存在实体名-" + runID}))
		assert.ElementsMatch(t, []string{}, runFilter(map[string]string{"entity_name": "中文不匹配-" + runID}))
	})

	t.Run("AK-2-020 服务端排序全表生效与跨页稳定性", func(t *testing.T) {
		f := sfNewEntityFixture(t, cli, testutil.UniqueEntityName())
		ids := make([]string, 25)
		tagByID := map[string]string{}
		for i := 0; i < 25; i++ {
			var tag string
			if i < 20 {
				tag = fmt.Sprintf("sortkey-%02d", i+5)
			} else {
				tag = fmt.Sprintf("sortkey-%02d", i-20)
			}
			id, _ := f.addKey(t, map[string]interface{}{"description": tag, "enabled": i < 20})
			ids[i] = id
			tagByID[id] = tag
		}
		entID := f.entID

		// Baseline page 1 in default order should not contain the smallest tag sortkey-00.
		baseP1, total, _ := sfListOK(t, cli, map[string]string{"entity_id": entID, "page": "1", "page_size": "20"})
		assert.Equal(t, 25, total)
		smallestID := ids[20]
		assert.NotContains(t, sfIDs(baseP1), smallestID, "smallest sortkey-00 must start on page 2 in default order")

		// description asc page 1 must bring sortkey-00..09 to page 1.
		p1, _, _ := sfListOK(t, cli, map[string]string{"entity_id": entID, "sort_by": "description", "sort_order": "asc", "page": "1", "page_size": "10"})
		p2, _, _ := sfListOK(t, cli, map[string]string{"entity_id": entID, "sort_by": "description", "sort_order": "asc", "page": "2", "page_size": "10"})
		p3, _, _ := sfListOK(t, cli, map[string]string{"entity_id": entID, "sort_by": "description", "sort_order": "asc", "page": "3", "page_size": "10"})
		require.Len(t, p1, 10)
		require.Len(t, p2, 10)
		require.Len(t, p3, 5)
		// ids[20..24] are sortkey-00..04; first 10 tags are sortkey-00..09 (ids[20..24] + ids[0..4]).
		expectedP1IDs := append(append([]string{}, ids[20:25]...), ids[0:5]...)
		assert.ElementsMatch(t, expectedP1IDs, sfIDs(p1), "smallest 10 tags must land on page 1 after global sort")
		merged := append(append(sfIDs(p1), sfIDs(p2)...), sfIDs(p3)...)
		assert.ElementsMatch(t, ids, merged)
		// Verify non-decreasing tag order across concatenated pages.
		allTags := []string{}
		for _, m := range append(append(append([]map[string]interface{}{}, p1...), p2...), p3...) {
			allTags = append(allTags, m["description"].(string))
		}
		for i := 0; i+1 < len(allTags); i++ {
			assert.LessOrEqual(t, allTags[i], allTags[i+1])
		}

		// DESC page 1 has largest 10 tags sortkey-15..24 (ids[10..19]).
		d1, _, _ := sfListOK(t, cli, map[string]string{"entity_id": entID, "sort_by": "description", "sort_order": "DESC", "page": "1", "page_size": "10"})
		assert.ElementsMatch(t, ids[10:20], sfIDs(d1))

		// enabled desc tie-breaker across 4 pages of size 8 -> 8/8/8/1, first 20 true then 5 false, all unique.
		allEnabledList := []map[string]interface{}{}
		for p := 1; p <= 4; p++ {
			lp, tt, _ := sfListOK(t, cli, map[string]string{"entity_id": entID, "sort_by": "enabled", "sort_order": "desc", "page_size": "8", "page": strconv.Itoa(p)})
			assert.Equal(t, 25, tt)
			allEnabledList = append(allEnabledList, lp...)
		}
		require.Len(t, allEnabledList, 25)
		for i := 0; i < 20; i++ {
			assert.Equal(t, true, allEnabledList[i]["enabled"], "index %d should be true", i)
		}
		for i := 20; i < 25; i++ {
			assert.Equal(t, false, allEnabledList[i]["enabled"], "index %d should be false", i)
		}
		assert.ElementsMatch(t, ids, sfIDs(allEnabledList))

		// create_time whitelist works with stable unique pagination.
		ctIDs := []string{}
		for p := 1; p <= 3; p++ {
			lp, _, _ := sfListOK(t, cli, map[string]string{"entity_id": entID, "sort_by": "create_time", "sort_order": "desc", "page_size": "10", "page": strconv.Itoa(p)})
			ctIDs = append(ctIDs, sfIDs(lp)...)
		}
		assert.ElementsMatch(t, ids, ctIDs)
	})
}

// TestAPIKeyListBackfillRestart covers AK-2-021: startup backfill populates legacy empty key_suffix rows.
func TestAPIKeyListBackfillRestart(t *testing.T) {
	mr := miniredis.NewMiniRedis()
	require.NoError(t, mr.Start())
	dbPath := filepath.Join(t.TempDir(), "suffix_reboot.db")
	ddlPath := filepath.Join("..", "..", "..", "..", "..", "db_ddl_sqlite.sql")
	require.FileExists(t, ddlPath)
	require.NoError(t, testutil.InitTestDB(dbPath, ddlPath))
	require.NoError(t, testutil.SeedTestData(dbPath))

	oldGlobalURL := testutil.GetClient().BaseURL
	t.Cleanup(func() {
		testutil.SetServerURL(oldGlobalURL)
		testutil.CleanupTestDB(dbPath)
		mr.Close()
	})

	sm1, err := testutil.StartServerWithSharedInfra(mr, dbPath)
	require.NoError(t, err)
	cli1 := &testutil.Client{BaseURL: strings.TrimRight(sm1.ServerURL, "/"), HTTPClient: &http.Client{Timeout: 20 * time.Second}}

	keysPlain := []string{
		"ak-backfill-" + strings.ToLower(testutil.RandomString(6)) + "-aa01",
		"ak-backfill-" + strings.ToLower(testutil.RandomString(6)) + "-bb02",
		"ak-backfill-" + strings.ToLower(testutil.RandomString(6)) + "-cc03",
		"ak-backfill-" + strings.ToLower(testutil.RandomString(6)) + "-dd04",
	}
	suffixes := []string{"aa01", "bb02", "cc03", "dd04"}
	keyIDs := make([]string, 4)
	for i, kp := range keysPlain {
		resp := sfPostOK(t, cli1, "/open-api/v1/api-keys", map[string]interface{}{"key": kp, "description": fmt.Sprintf("backfill-%d", i)})
		keyIDs[i] = mustDataString(t, resp, "id")
	}

	db1 := testutil.OpenDB(t, sm1)
	for i, id := range keyIDs {
		var suf string
		require.NoError(t, db1.QueryRow(`SELECT key_suffix FROM api_keys WHERE id = ?`, id).Scan(&suf))
		require.Equal(t, suffixes[i], suf)
	}

	createdAtBefore := map[string]string{}
	cipherBefore := map[string]string{}
	for _, id := range keyIDs {
		var ts, cipher string
		require.NoError(t, db1.QueryRow(`SELECT CAST(created_at AS TEXT), api_key FROM api_keys WHERE id = ?`, id).Scan(&ts, &cipher))
		createdAtBefore[id] = ts
		cipherBefore[id] = cipher
	}

	res, err := db1.Exec(`UPDATE api_keys SET key_suffix = '' WHERE id IN (?, ?, ?, ?)`, keyIDs[0], keyIDs[1], keyIDs[2], keyIDs[3])
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	require.Equal(t, int64(4), n)
	require.NoError(t, db1.Close())

	sm1.Shutdown()

	sm2, err := testutil.StartServerWithSharedInfra(mr, dbPath)
	require.NoError(t, err)
	t.Cleanup(sm2.Shutdown)
	cli2 := &testutil.Client{BaseURL: strings.TrimRight(sm2.ServerURL, "/"), HTTPClient: &http.Client{Timeout: 20 * time.Second}}

	t.Run("AK-2-021 启动自动回填后尾号可查且数据不变", func(t *testing.T) {
		for i, kp := range keysPlain {
			list, total, _ := sfListOK(t, cli2, map[string]string{"key_suffix": suffixes[i]})
			assert.Equal(t, 1, total)
			require.Len(t, list, 1)
			assert.Equal(t, kp, list[0]["key"])
			assert.Equal(t, keyIDs[i], list[0]["id"])
			_, ok := list[0]["key_suffix"]
			assert.False(t, ok)
		}

		db2 := testutil.OpenDB(t, sm2)
		defer db2.Close()
		for i, id := range keyIDs {
			var suf, ts, cipher string
			require.NoError(t, db2.QueryRow(`SELECT key_suffix, CAST(created_at AS TEXT), api_key FROM api_keys WHERE id = ?`, id).Scan(&suf, &ts, &cipher))
			assert.Equal(t, suffixes[i], suf)
			assert.Equal(t, createdAtBefore[id], ts, "created_at must not be modified by backfill")
			assert.Equal(t, cipherBefore[id], cipher, "api_key ciphertext/value must not be modified by backfill")
		}
	})
}

// TestAPIKeyListEncryptedFilterPerf covers AK-2-022: encrypted at rest + constant pre-query SQL counts.
func TestAPIKeyListEncryptedFilterPerf(t *testing.T) {
	keyDir := t.TempDir()
	keyFile := filepath.Join(keyDir, "master.keys")
	rawKey := make([]byte, 32)
	for i := range rawKey {
		rawKey[i] = byte(i + 31)
	}
	content := "ActiveKeyID = 1\n[Keys]\n  1 = \"" + base64.StdEncoding.EncodeToString(rawKey) + "\"\n"
	require.NoError(t, os.WriteFile(keyFile, []byte(content), 0o600))
	extraTOML := fmt.Sprintf("[Security]\nMasterKeyFile = \"%s\"\n", filepath.ToSlash(keyFile))

	oldGlobalURL := testutil.GetClient().BaseURL
	smEnc, err := testutil.StartServerWithMonitorAuto(extraTOML)
	require.NoError(t, err)
	t.Cleanup(func() {
		smEnc.Shutdown()
		testutil.SetServerURL(oldGlobalURL)
	})
	require.NotEmpty(t, smEnc.MonitorURL)
	cli := &testutil.Client{BaseURL: strings.TrimRight(smEnc.ServerURL, "/"), HTTPClient: &http.Client{Timeout: 20 * time.Second}}

	runID := strings.ToLower(testutil.RandomString(6))
	keys := make([]string, 25)
	ids := make([]string, 25)
	for i := 0; i < 25; i++ {
		var tail string
		if i < 2 {
			tail = "dup1"
		} else {
			tail = fmt.Sprintf("u%03d", i) // 4 chars: u002..u024
		}
		kp := fmt.Sprintf("ak-enc-%s-%02d-%s", runID, i, tail)
		keys[i] = kp
		body := map[string]interface{}{"key": kp, "description": fmt.Sprintf("enc-filter-%d", i)}
		if i < 10 {
			body["rate_limit_policy"] = map[string]interface{}{
				"enabled": true,
				"rules": map[string]interface{}{
					"tpm": []interface{}{map[string]interface{}{"name": "tpm_1", "model": "*", "window_minutes": 1, "max_tokens": 1000, "step_minutes": 1}},
					"rpm": []interface{}{},
				},
			}
		}
		resp := sfPostOK(t, cli, "/open-api/v1/api-keys", body)
		ids[i] = mustDataString(t, resp, "id")
	}

	// Make last 5 rows have NULL rate_limit_policy_id; do DB checks first then close DB handle before HTTP calls.
	db := testutil.OpenDB(t, smEnc)
	_, err = db.Exec(`UPDATE api_keys SET rate_limit_policy_id = NULL WHERE id IN (?, ?, ?, ?, ?)`, ids[20], ids[21], ids[22], ids[23], ids[24])
	require.NoError(t, err)
	for i := 0; i < 3; i++ {
		var cipher, suffix string
		require.NoError(t, db.QueryRow(`SELECT api_key, key_suffix FROM api_keys WHERE id = ?`, ids[i]).Scan(&cipher, &suffix))
		require.True(t, strings.HasPrefix(cipher, "enc$v1$"), "expected encrypted envelope, got prefix %q", cipher)
		assert.Greater(t, len(cipher), 20)
		assert.NotContains(t, cipher, keys[i][:12])
		assert.Equal(t, keys[i][len(keys[i])-4:], suffix)
	}
	require.NoError(t, db.Close())

	t.Run("AK-2-022 加密态下 Key/尾号检索正常", func(t *testing.T) {
		list, total, _ := sfListOK(t, cli, map[string]string{"key": keys[3]})
		assert.Equal(t, 1, total)
		require.Len(t, list, 1)
		assert.Equal(t, keys[3], list[0]["key"])

		_, total, _ = sfListOK(t, cli, map[string]string{"key": keys[3][5:12]})
		assert.Equal(t, 0, total)

		list, total, _ = sfListOK(t, cli, map[string]string{"key_suffix": "dup1"})
		assert.Equal(t, 2, total)
		assert.ElementsMatch(t, ids[0:2], sfIDs(list))

		trueList, trueTotal, _ := sfListOK(t, cli, map[string]string{"rate_limit_policy_enabled": "true", "page_size": "100"})
		assert.Equal(t, 10, trueTotal)
		assert.ElementsMatch(t, ids[0:10], sfIDs(trueList))
		falseList, falseTotal, _ := sfListOK(t, cli, map[string]string{"rate_limit_policy_enabled": "false", "page_size": "100"})
		assert.Equal(t, 15, falseTotal)
		assert.ElementsMatch(t, ids[10:25], sfIDs(falseList))
	})

	// SQL count lock: pre-query SQL increments must be exactly K per K requests, independent of page_size.
	t.Run("AK-2-022 关联筛选预查 SQL 常数级", func(t *testing.T) {
		runBatch := func(params map[string]string, times int) {
			for i := 0; i < times; i++ {
				_, _, _ = sfListOK(t, cli, params)
			}
		}
		p20 := map[string]string{"rate_limit_policy_enabled": "false", "page": "1", "page_size": "20"}
		p1 := map[string]string{"rate_limit_policy_enabled": "false", "page": "1", "page_size": "1"}

		// warmup
		runBatch(p20, 1)

		// List query and COUNT query each run 1 narrow ID pre-query per request -> 2 per HTTP request,
		// strictly constant and independent of page_size.
		preDeltas := map[string]float64{}
		for _, entry := range []struct {
			name string
			q    map[string]string
		}{{"ps20", p20}, {"ps1", p1}} {
			before := sfScrapeFilterSQL(t, smEnc.MonitorURL)
			runBatch(entry.q, 5)
			after := sfScrapeFilterSQL(t, smEnc.MonitorURL)
			assert.Equal(t, float64(5), after.apiKeysSelect-before.apiKeysSelect, "5 requests must issue exactly 5 paged api_keys SELECTs")
			assert.Equal(t, float64(5), after.apiKeysCount-before.apiKeysCount, "5 requests must issue exactly 5 COUNT(*)")
			assert.Equal(t, float64(10), after.rateLimitPre-before.rateLimitPre, "5 requests must issue exactly 10 rate_limit_policies pre-query SELECTs (list+count)")
			preDeltas[entry.name] = after.rateLimitPre - before.rateLimitPre
		}
		assert.Equal(t, preDeltas["ps20"], preDeltas["ps1"], "pre-query SQL count must not depend on page_size")

		// quota_plan_unlimited=true pre-query also 2 per request (list + count).
		qpParams := map[string]string{"quota_plan_unlimited": "true", "page": "1", "page_size": "20"}
		beforeQ := sfScrapeFilterSQL(t, smEnc.MonitorURL)
		runBatch(qpParams, 5)
		afterQ := sfScrapeFilterSQL(t, smEnc.MonitorURL)
		assert.Equal(t, float64(5), afterQ.apiKeysSelect-beforeQ.apiKeysSelect)
		assert.Equal(t, float64(5), afterQ.apiKeysCount-beforeQ.apiKeysCount)
		assert.Equal(t, float64(10), afterQ.quotaPlanPre-beforeQ.quotaPlanPre)
	})
}

type filterSQLCounters struct {
	apiKeysSelect float64
	apiKeysCount  float64
	rateLimitPre  float64
	quotaPlanPre  float64
}

func sfScrapeFilterSQL(t *testing.T, monitorURL string) filterSQLCounters {
	t.Helper()
	resp, err := http.Get(monitorURL + "/monitor/metrics")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	var out filterSQLCounters
	for _, line := range strings.Split(string(body), "\n") {
		if !strings.HasPrefix(line, "sql_access{") {
			continue
		}
		sqlStart := strings.Index(line, `sql="`)
		if sqlStart < 0 {
			continue
		}
		rest := line[sqlStart+5:]
		sqlEnd := strings.IndexByte(rest, '"')
		if sqlEnd < 0 {
			continue
		}
		labelSQL := strings.ToLower(rest[:sqlEnd])
		fields := strings.Fields(line)
		val, err := strconv.ParseFloat(fields[len(fields)-1], 64)
		if err != nil {
			continue
		}

		if strings.Contains(labelSQL, "from api_keys") {
			if strings.Contains(labelSQL, "count(*)") {
				out.apiKeysCount += val
			} else {
				out.apiKeysSelect += val
			}
		}
		if strings.Contains(labelSQL, "in(") {
			continue
		}
		if strings.Contains(labelSQL, "from rate_limit_policies") {
			out.rateLimitPre += val
		}
		if strings.Contains(labelSQL, "from quota_plans") {
			out.quotaPlanPre += val
		}
	}
	return out
}
