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
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/glebarez/go-sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/api_key"
	"github.com/rainway-ai-gateway/ai-gateway-api/stateful"
)

func setupListFilterStorager(t *testing.T) (*APIKeyStorager, *sql.DB, lib.DBContextFactory) {
	t.Helper()
	oldConf := stateful.DefaultConfig
	stateful.DefaultConfig = &stateful.Config{}
	require.NoError(t, stateful.LoadSecretRing()) // empty MasterKeyFile -> encryption off
	t.Cleanup(func() {
		stateful.DefaultConfig = oldConf
		_ = stateful.LoadSecretRing()
	})

	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)

	_, err = db.Exec(`
CREATE TABLE api_keys (
  inner_id INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL DEFAULT '',
  enable INTEGER NOT NULL DEFAULT 0,
  api_key TEXT NOT NULL DEFAULT '',
  api_key_hash TEXT NOT NULL DEFAULT '',
  key_suffix TEXT NOT NULL DEFAULT '',
  description TEXT DEFAULT '',
  unlimited_quota INTEGER DEFAULT 0,
  product_name TEXT NOT NULL DEFAULT '',
  expired_time INTEGER NOT NULL DEFAULT -1,
  allowed_models TEXT,
  subnet TEXT,
  entity_id TEXT DEFAULT NULL,
  quota_plan_id INTEGER DEFAULT NULL,
  rate_limit_policy_id INTEGER DEFAULT NULL,
  route_rules_id INTEGER DEFAULT NULL,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE (id)
);
CREATE TABLE quota_plans (
  id INTEGER PRIMARY KEY,
  unlimited INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE rate_limit_policies (
  id INTEGER PRIMARY KEY,
  enabled INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE entities (
  entity_id TEXT PRIMARY KEY,
  name TEXT NOT NULL DEFAULT ''
);`)
	require.NoError(t, err)

	factory := lib.DBContextFactory(func(ctx context.Context, ops ...*lib.Op) (*lib.DBContext, error) {
		return lib.NewDBContext(ctx, db), nil
	})
	return NewAPIKeyStorager(factory), db, factory
}

func enableTestKeyring(t *testing.T) {
	t.Helper()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 11)
	}
	content := "ActiveKeyID = 1\n[Keys]\n  1 = \"" + base64.StdEncoding.EncodeToString(key) + "\"\n"
	path := filepath.Join(t.TempDir(), "master.keys")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	stateful.DefaultConfig.Security.MasterKeyFile = path
	require.NoError(t, stateful.LoadSecretRing())
	require.NotNil(t, stateful.SecretRing())
}

type listKeySeed struct {
	id       string
	key      string
	desc     string
	enabled  bool
	entityID *string
	planID   *int64
	policyID *int64
}

func seedListKey(t *testing.T, ctx context.Context, s *APIKeyStorager, k listKeySeed) {
	t.Helper()
	enabled := k.enabled
	desc := k.desc
	_, err := s.CreateAPIKey(ctx, &api_key.APIKeyParam{
		ID:                lib.PString(k.id),
		Key:               lib.PString(k.key),
		Description:       &desc,
		Enable:            &enabled,
		ProductName:       lib.PString("AI_product"),
		EntityID:          k.entityID,
		QuotaPlanID:       k.planID,
		RateLimitPolicyID: k.policyID,
	})
	require.NoError(t, err)
}

func idsOf(list []*api_key.APIKeyParam) []string {
	out := make([]string, 0, len(list))
	for _, item := range list {
		if item != nil && item.ID != nil {
			out = append(out, *item.ID)
		}
	}
	return out
}

func assertListMatchesFilter(t *testing.T, ctx context.Context, s *APIKeyStorager, filter *api_key.APIKeyFilter, wantIDs []string, msgAndArgs ...interface{}) {
	t.Helper()
	list, err := s.FetchAPIKeyList(ctx, filter)
	require.NoError(t, err)
	assert.ElementsMatch(t, wantIDs, idsOf(list), msgAndArgs...)
	cnt, err := s.CountAPIKeyList(ctx, filter)
	require.NoError(t, err)
	assert.Equal(t, int64(len(wantIDs)), cnt, "COUNT(*) must match unpaginated filter result")
}

func TestAPIKeyServerFilter_FuzzyExactAndSorting(t *testing.T) {
	s, _, _ := setupListFilterStorager(t)
	ctx := context.Background()

	seedListKey(t, ctx, s, listKeySeed{id: "proj-a-one", key: "ak-alpha-k3m7", desc: "支付网关生产", enabled: true})
	seedListKey(t, ctx, s, listKeySeed{id: "proj-a-two", key: "ak-bravo-k3m7", desc: "支付网关预发", enabled: true})
	seedListKey(t, ctx, s, listKeySeed{id: "proj-b-three", key: "ak-charlie-zz99", desc: "报表系统", enabled: false})
	seedListKey(t, ctx, s, listKeySeed{id: "other-alpha", key: "ak-delta-zz99", desc: "无关描述", enabled: true})

	// Fuzzy ID / description and their AND combination, plus total ignoring page.
	page, size := 1, 1
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{IDLike: lib.PString("proj-a")}, []string{"proj-a-one", "proj-a-two"})
	cntWithPage, err := s.CountAPIKeyList(ctx, &api_key.APIKeyFilter{IDLike: lib.PString("proj-a"), Page: &page, PageSize: &size})
	require.NoError(t, err)
	assert.Equal(t, int64(2), cntWithPage, "COUNT ignores Page/PageSize")
	onePage, err := s.FetchAPIKeyList(ctx, &api_key.APIKeyFilter{IDLike: lib.PString("proj-a"), Page: &page, PageSize: &size})
	require.NoError(t, err)
	assert.Len(t, onePage, 1, "pagination LIMIT still applies to list")

	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{DescriptionLike: lib.PString("支付网关")}, []string{"proj-a-one", "proj-a-two"})
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{IDLike: lib.PString("proj"), DescriptionLike: lib.PString("生产")}, []string{"proj-a-one"})

	// Empty fuzzy strings ignored; enabled filter AND works.
	enabled := false
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{IDLike: lib.PString(""), DescriptionLike: lib.PString(""), Enabled: &enabled}, []string{"proj-b-three"})

	// Exact key via hash vs partial fragment.
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{Key: lib.PString("ak-alpha-k3m7")}, []string{"proj-a-one"})
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{Key: lib.PString("alpha-k3")}, []string{})
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{Key: lib.PString("ak-alpha-k3m7%")}, []string{}, "LIKE wildcard must not affect = key_hash")

	// Sorting whitelist: id desc across 2 pages returns exact expected order.
	sortedIDs := make([]string, 0, 4)
	for p := 1; p <= 2; p++ {
		pp, ps := p, 2
		list, err := s.FetchAPIKeyList(ctx, &api_key.APIKeyFilter{
			Page: &pp, PageSize: &ps, SortBy: lib.PString("id"), SortOrder: lib.PString("desc"),
		})
		require.NoError(t, err)
		sortedIDs = append(sortedIDs, idsOf(list)...)
	}
	assert.Equal(t, []string{"proj-b-three", "proj-a-two", "proj-a-one", "other-alpha"}, sortedIDs)

	// Tie-breaker stability: sort by enabled (3 true, 1 false) desc -> true group (inner_id asc) then false.
	tiePageIDs := make([]string, 0, 4)
	for p := 1; p <= 4; p++ {
		pp, ps := p, 1
		list, err := s.FetchAPIKeyList(ctx, &api_key.APIKeyFilter{
			Page: &pp, PageSize: &ps, SortBy: lib.PString("enabled"), SortOrder: lib.PString("desc"),
		})
		require.NoError(t, err)
		tiePageIDs = append(tiePageIDs, idsOf(list)...)
	}
	assert.Equal(t, []string{"proj-a-one", "proj-a-two", "other-alpha", "proj-b-three"}, tiePageIDs,
		"same-value rows across pages must be ordered by inner_id ASC without duplicates/omissions")

	// Default sort is inner_id ASC regardless of insertion description order.
	defList, err := s.FetchAPIKeyList(ctx, &api_key.APIKeyFilter{})
	require.NoError(t, err)
	assert.Equal(t, []string{"proj-a-one", "proj-a-two", "proj-b-three", "other-alpha"}, idsOf(defList))
}

func TestAPIKeyServerFilter_KeySuffixEncryptedAndWritePath(t *testing.T) {
	s, db, _ := setupListFilterStorager(t)
	enableTestKeyring(t)
	ctx := context.Background()

	seedListKey(t, ctx, s, listKeySeed{id: "k-alpha", key: "ak-secret-alpha-1111", desc: "alpha", enabled: true})
	seedListKey(t, ctx, s, listKeySeed{id: "k-beta", key: "ak-secret-beta-1111", desc: "beta", enabled: true}) // shares suffix 1111
	seedListKey(t, ctx, s, listKeySeed{id: "k-gamma", key: "ak-secret-gamma-2222", desc: "gamma", enabled: true})

	var storedCipher, storedSuffix string
	require.NoError(t, db.QueryRow(`SELECT api_key, key_suffix FROM api_keys WHERE id = ?`, "k-alpha").Scan(&storedCipher, &storedSuffix))
	assert.True(t, strings.HasPrefix(storedCipher, "enc$v1$"), "api_key column must be encrypted when keyring loaded")
	assert.NotContains(t, storedCipher, "ak-secret", "ciphertext must not contain plaintext prefix")
	assert.Equal(t, "1111", storedSuffix)

	// Suffix filter returns both colliding suffix candidates, list decrypted key matches plaintext, APIKeyParam has no KeySuffix JSON.
	list, err := s.FetchAPIKeyList(ctx, &api_key.APIKeyFilter{KeySuffix: lib.PString("1111")})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"k-alpha", "k-beta"}, idsOf(list))
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{KeySuffix: lib.PString("1111"), Enabled: boolPtr(true)}, []string{"k-alpha", "k-beta"})
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{KeySuffix: lib.PString("")}, []string{"k-alpha", "k-beta", "k-gamma"}, "empty KeySuffix must not match default '' rows")

	// PATCH description only (Key omitted) preserves key_suffix and key.
	newDesc := "only-desc-updated"
	affected, err := s.UpdateAPIKey(ctx, &api_key.APIKeyFilter{ID: lib.PString("k-alpha")}, &api_key.APIKeyParam{Description: &newDesc})
	require.NoError(t, err)
	assert.Equal(t, int64(1), affected)
	require.NoError(t, db.QueryRow(`SELECT key_suffix FROM api_keys WHERE id = ?`, "k-alpha").Scan(&storedSuffix))
	assert.Equal(t, "1111", storedSuffix)
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{Key: lib.PString("ak-secret-alpha-1111")}, []string{"k-alpha"})

	// Updating Key explicitly changes key_suffix alongside key_hash.
	updatedKey := "ak-secret-alpha-new-9999"
	_, err = s.UpdateAPIKey(ctx, &api_key.APIKeyFilter{ID: lib.PString("k-alpha")}, &api_key.APIKeyParam{Key: &updatedKey})
	require.NoError(t, err)
	require.NoError(t, db.QueryRow(`SELECT key_suffix FROM api_keys WHERE id = ?`, "k-alpha").Scan(&storedSuffix))
	assert.Equal(t, "9999", storedSuffix)
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{KeySuffix: lib.PString("9999")}, []string{"k-alpha"})
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{KeySuffix: lib.PString("1111")}, []string{"k-beta"})
}

func boolPtr(b bool) *bool { return &b }

func TestAPIKeyServerFilter_AssociatedFiltersAndNullSemantics(t *testing.T) {
	s, db, _ := setupListFilterStorager(t)
	ctx := context.Background()

	_, err := db.Exec(`INSERT INTO quota_plans (id, unlimited) VALUES (1, 0), (2, 1)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO rate_limit_policies (id, enabled) VALUES (10, 1), (20, 0)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO entities (entity_id, name) VALUES ('ent-a', '张三团队'), ('ent-b', '李四团队')`)
	require.NoError(t, err)

	entA, entB := "ent-a", "ent-b"
	plan1, plan2 := int64(1), int64(2)
	pol10, pol20 := int64(10), int64(20)
	seedListKey(t, ctx, s, listKeySeed{id: "A", key: "ak-A-0001", desc: "a", enabled: true, entityID: &entA, planID: &plan1, policyID: &pol10})
	seedListKey(t, ctx, s, listKeySeed{id: "B", key: "ak-B-0002", desc: "b", enabled: true, entityID: &entB, planID: &plan2, policyID: &pol20})
	seedListKey(t, ctx, s, listKeySeed{id: "C", key: "ak-C-0003", desc: "c", enabled: true}) // all FK NULL
	seedListKey(t, ctx, s, listKeySeed{id: "D", key: "ak-D-0004", desc: "d", enabled: true, entityID: &entA, policyID: &pol20})

	// quota_plan_unlimited
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{QuotaPlanUnlimited: boolPtr(true)}, []string{"B"})
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{QuotaPlanUnlimited: boolPtr(false)}, []string{"A", "C", "D"})

	// rate_limit_policy_enabled (false includes NULL foreign keys C and NULL-policy D)
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{RateLimitPolicyEnabled: boolPtr(true)}, []string{"A"})
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{RateLimitPolicyEnabled: boolPtr(false)}, []string{"B", "C", "D"})

	// entity_name fuzzy (excludes unmounted NULL rows)
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{EntityNameLike: lib.PString("张三")}, []string{"A", "D"})
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{EntityNameLike: lib.PString("团队")}, []string{"A", "B", "D"})

	// matchNone positive pre-query: returns empty non-nil list and count 0 without IN () error.
	emptyList, err := s.FetchAPIKeyList(ctx, &api_key.APIKeyFilter{EntityNameLike: lib.PString("不存在的实体名")})
	require.NoError(t, err)
	assert.NotNil(t, emptyList)
	assert.Empty(t, emptyList)
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{EntityNameLike: lib.PString("不存在的实体名")}, []string{})

	// Multi-condition AND combining two false COALESCE filters + entity_name:
	// plan_unlimited=false -> {A,C,D}; rate_enabled=false -> {B,C,D}; entity_name='张三' -> {A,D}; intersection = {D}.
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{
		QuotaPlanUnlimited:     boolPtr(false),
		RateLimitPolicyEnabled: boolPtr(false),
		EntityNameLike:         lib.PString("张三"),
	}, []string{"D"})
}

func TestAPIKeyServerFilter_AssociatedFalseWithEmptyMatchedSet(t *testing.T) {
	s, _, _ := setupListFilterStorager(t)
	ctx := context.Background()
	// quota_plans table has no rows: keys have either NULL plan or non-existent plan 9.
	plan9 := int64(9)
	seedListKey(t, ctx, s, listKeySeed{id: "null-plan", key: "ak-np-1111", desc: "a", enabled: true})
	seedListKey(t, ctx, s, listKeySeed{id: "dangling-plan", key: "ak-dp-2222", desc: "b", enabled: true, planID: &plan9})

	// quota_plans table is completely empty -> ids empty for false -> vals = [0] -> matches only NULL FK rows.
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{QuotaPlanUnlimited: boolPtr(false)}, []string{"null-plan"})
	// true pre-query empty -> matchNone short-circuit.
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{QuotaPlanUnlimited: boolPtr(true)}, []string{})
}

func TestBackfillAPIKeySuffix_MixedPlainCipherMultiBatchAndIdempotent(t *testing.T) {
	s, db, factory := setupListFilterStorager(t)
	enableTestKeyring(t)
	ctx := context.Background()

	encPlain, err := stateful.EncryptIfEnabled("ak-encrypted-tail7x")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(encPlain, "enc$v1$"))

	// 10 rows (> batchSize 3) with key_suffix='' plus 1 already-filled row (must not be touched).
	legacyPlain := "ak-legacy-plain-7777"
	_, err = db.Exec(`INSERT INTO api_keys (id, enable, api_key, key_suffix, description, product_name, created_at, updated_at)
		VALUES ('legacy-enc', 1, ?, '', 'e', 'AI_product', '2020-01-02 03:04:05', '2020-01-02 03:04:05')`, encPlain)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO api_keys (id, enable, api_key, key_suffix, description, product_name, created_at, updated_at)
		VALUES ('legacy-plain', 1, ?, '', 'p', 'AI_product', '2020-01-02 03:04:05', '2020-01-02 03:04:05')`, legacyPlain)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO api_keys (id, enable, api_key, key_suffix, description, product_name)
		VALUES ('legacy-short', 1, 'ab', '', 's', 'AI_product')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO api_keys (id, enable, api_key, key_suffix, description, product_name)
		VALUES ('already-filled', 1, 'ak-already-zzzz', 'zzzz', 'f', 'AI_product')`)
	require.NoError(t, err)
	for i := 0; i < 10; i++ {
		plain := "ak-bulk-" + strings.Repeat(string(rune('a'+i)), 3) + "-tail"
		_, err = db.Exec(`INSERT INTO api_keys (id, enable, api_key, key_suffix, description, product_name) VALUES (?, 1, ?, '', 'bulk', 'AI_product')`,
			"bulk-"+string(rune('0'+i)), plain)
		require.NoError(t, err)
	}

	updated, err := BackfillAPIKeySuffix(ctx, factory, 3)
	require.NoError(t, err)
	assert.Equal(t, int64(13), updated, "all 13 previously-empty non-empty keys backfilled once across batches")

	var gotSuffix string
	require.NoError(t, db.QueryRow(`SELECT key_suffix FROM api_keys WHERE id = 'legacy-enc'`).Scan(&gotSuffix))
	assert.Equal(t, "il7x", gotSuffix)
	require.NoError(t, db.QueryRow(`SELECT key_suffix FROM api_keys WHERE id = 'legacy-plain'`).Scan(&gotSuffix))
	assert.Equal(t, "7777", gotSuffix)
	require.NoError(t, db.QueryRow(`SELECT key_suffix FROM api_keys WHERE id = 'legacy-short'`).Scan(&gotSuffix))
	assert.Equal(t, "ab", gotSuffix)
	require.NoError(t, db.QueryRow(`SELECT key_suffix FROM api_keys WHERE id = 'already-filled'`).Scan(&gotSuffix))
	assert.Equal(t, "zzzz", gotSuffix)

	// Ciphertext value and created_at unchanged by backfill UPDATE.
	var afterCipher string
	var createdAtStr string
	require.NoError(t, db.QueryRow(`SELECT api_key, CAST(created_at AS TEXT) FROM api_keys WHERE id = 'legacy-enc'`).Scan(&afterCipher, &createdAtStr))
	assert.Equal(t, encPlain, afterCipher)
	assert.True(t, strings.HasPrefix(createdAtStr, "2020-01-02"), "created_at preserved, got %s", createdAtStr)

	// Second run is a no-op (idempotent).
	updated2, err := BackfillAPIKeySuffix(ctx, factory, 3)
	require.NoError(t, err)
	assert.Equal(t, int64(0), updated2)

	// Searchable via API storager filter after backfill.
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{KeySuffix: lib.PString("7777")}, []string{"legacy-plain"})
	assertListMatchesFilter(t, ctx, s, &api_key.APIKeyFilter{KeySuffix: lib.PString("7777"), IDLike: lib.PString("legacy")}, []string{"legacy-plain"})
}

func TestBackfillAPIKeySuffix_FailFastOnMissingColumnAndCorruptCipher(t *testing.T) {
	t.Run("missing key_suffix column", func(t *testing.T) {
		oldConf := stateful.DefaultConfig
		stateful.DefaultConfig = &stateful.Config{}
		t.Cleanup(func() { stateful.DefaultConfig = oldConf })
		db, err := sql.Open("sqlite", ":memory:")
		require.NoError(t, err)
		defer db.Close()
		db.SetMaxOpenConns(1)
		_, err = db.Exec(`CREATE TABLE api_keys (inner_id INTEGER PRIMARY KEY AUTOINCREMENT, api_key TEXT NOT NULL DEFAULT '')`)
		require.NoError(t, err)
		factory := lib.DBContextFactory(func(ctx context.Context, ops ...*lib.Op) (*lib.DBContext, error) {
			return lib.NewDBContext(ctx, db), nil
		})
		_, err = BackfillAPIKeySuffix(context.Background(), factory, 10)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "db_ddl_upgrade_key_suffix.sql")
	})

	t.Run("corrupt ciphertext fails instead of silent bad suffix", func(t *testing.T) {
		_, db, factory := setupListFilterStorager(t)
		enableTestKeyring(t)
		_, err := db.Exec(`INSERT INTO api_keys (id, api_key, key_suffix, product_name) VALUES ('bad-cipher', 'enc$v1$not-valid-envelope', '', 'AI_product')`)
		require.NoError(t, err)
		_, err = BackfillAPIKeySuffix(context.Background(), factory, 10)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "decrypt for key_suffix backfill")
	})
}

func TestKeyLast4EdgeCases(t *testing.T) {
	assert.Equal(t, "", keyLast4(""))
	assert.Equal(t, "a", keyLast4("a"))
	assert.Equal(t, "abc", keyLast4("abc"))
	assert.Equal(t, "abcd", keyLast4("abcd"))
	assert.Equal(t, "cdef", keyLast4("abcdef"))
}
