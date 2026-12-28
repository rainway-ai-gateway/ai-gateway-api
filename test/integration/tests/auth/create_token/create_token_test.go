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

package auth_test

import (
	"os"
	"testing"

	"github.com/rainway-ai-gateway/ai-gateway-api/integration/testutil"
)

var sm *testutil.ServerManager

func TestMain(m *testing.M) {
	var err error
	sm, err = testutil.StartServer()
	if err != nil {
		panic("failed to start server: " + err.Error())
	}
	code := m.Run()
	sm.Shutdown()
	os.Exit(code)
}

func TestAuth_CreateToken(t *testing.T) {
	tokenDup := testutil.UniqueTokenName()
	if _, err := testutil.CreateToken(tokenDup, "System"); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	tests := []struct {
		name     string
		body     map[string]interface{}
		wantCode int
	}{
		{
			name:     "AUTH-9-001 创建 System Token",
			body:     map[string]interface{}{"name": testutil.UniqueTokenName(), "scope": "System"},
			wantCode: 200,
		},
		{
			name:     "AUTH-9-002 创建 Support Token",
			body:     map[string]interface{}{"name": testutil.UniqueTokenName(), "scope": "Support"},
			wantCode: 200,
		},
		{
			name:     "AUTH-9-003 创建 Token 缺少 name",
			body:     map[string]interface{}{"scope": "System"},
			wantCode: 422,
		},
		{
			name:     "AUTH-9-004 创建 Token 非法 scope",
			body:     map[string]interface{}{"name": testutil.UniqueTokenName(), "scope": "Product"},
			wantCode: 422,
		},
		{
			name:     "AUTH-9-005 重复创建 Token",
			body:     map[string]interface{}{"name": tokenDup, "scope": "System"},
			wantCode: 555,
		},
		{
			name:     "AUTH-9-006 非法 token name（以 . 开头）",
			body:     map[string]interface{}{"name": ".badtoken", "scope": "System"},
			wantCode: 422,
		},
		{
			name:     "AUTH-9-007 保留 token name（default）",
			body:     map[string]interface{}{"name": "default", "scope": "System"},
			wantCode: 422,
		},
		{
			name:     "AUTH-9-008 token name 包含空白",
			body:     map[string]interface{}{"name": "bad token", "scope": "System"},
			wantCode: 422,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := testutil.GetClient().Post("/open-api/v1/auth/tokens", tt.body)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			if resp.ErrNum != tt.wantCode {
				t.Errorf("expected ErrNum=%d, got ErrNum=%d, ErrMsg=%s", tt.wantCode, resp.ErrNum, resp.ErrMsg)
			}
		})
	}

	t.Run("AUTH-9-009 创建 SystemReadonly Token 及只读权限验证", func(t *testing.T) {
		name := testutil.UniqueTokenName()
		resp, err := testutil.GetClient().Post("/open-api/v1/auth/tokens", map[string]interface{}{
			"name":  name,
			"scope": "SystemReadonly",
		})
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		testutil.AssertSuccess(t, resp)
		testutil.AssertDataFieldNotEmpty(t, resp, "token")
		t.Cleanup(func() {
			_ = testutil.DeleteToken(name)
		})

		tokenVal, err := testutil.GetDataField(resp, "token")
		if err != nil {
			t.Fatalf("get token field failed: %v", err)
		}
		rawToken, ok := tokenVal.(string)
		if !ok || rawToken == "" {
			t.Fatalf("unexpected token value: %v", tokenVal)
		}

		detailPath := "/open-api/v1/auth/tokens/" + name
		detail, err := testutil.GetClient().Get(detailPath)
		if err != nil {
			t.Fatalf("detail request failed: %v", err)
		}
		testutil.AssertSuccess(t, detail)
		testutil.AssertDataFieldEquals(t, detail, "name", name)
		testutil.AssertDataFieldEquals(t, detail, "scope", "SystemReadonly")

		roClient := *testutil.GetClient()
		roClient.Token = ""
		roClient.Headers = map[string]string{"Authorization": "Token " + rawToken}

		readResp, err := roClient.Get(detailPath)
		if err != nil {
			t.Fatalf("readonly token read failed: %v", err)
		}
		testutil.AssertSuccess(t, readResp)

		delResp, err := roClient.Delete(detailPath)
		if err != nil {
			t.Fatalf("readonly token delete request failed: %v", err)
		}
		if delResp.ErrNum != 402 {
			t.Errorf("expected readonly write denied ErrNum=402, got %d (%s)", delResp.ErrNum, delResp.ErrMsg)
		}

		after, err := testutil.GetClient().Get(detailPath)
		if err != nil {
			t.Fatalf("readback after rejected write failed: %v", err)
		}
		testutil.AssertSuccess(t, after)
		testutil.AssertDataFieldEquals(t, after, "scope", "SystemReadonly")
	})

	t.Run("AUTH-9-010 非法/边界 scope 矩阵与拒绝后零变更", func(t *testing.T) {
		cases := []struct {
			name      string
			extraBody map[string]interface{}
		}{
			{name: "empty scope", extraBody: map[string]interface{}{"scope": ""}},
			{name: "missing scope", extraBody: map[string]interface{}{}},
			{name: "null scope", extraBody: map[string]interface{}{"scope": nil}},
			{name: "case mismatch scope", extraBody: map[string]interface{}{"scope": "systemreadonly"}},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				tokenName := testutil.UniqueTokenName()
				body := map[string]interface{}{"name": tokenName}
				for k, v := range tc.extraBody {
					body[k] = v
				}

				resp, err := testutil.GetClient().Post("/open-api/v1/auth/tokens", body)
				if err != nil {
					t.Fatalf("request failed: %v", err)
				}
				if resp.ErrNum != 422 {
					t.Errorf("expected ErrNum=422, got ErrNum=%d, ErrMsg=%s", resp.ErrNum, resp.ErrMsg)
				}

				detail, err := testutil.GetClient().Get("/open-api/v1/auth/tokens/" + tokenName)
				if err != nil {
					t.Fatalf("readback request failed: %v", err)
				}
				if detail.ErrNum == 200 {
					t.Errorf("rejected scope token must not be persisted, but detail returned 200 for %s", tokenName)
				}
			})
		}
	})

	t.Cleanup(func() {
		testutil.DeleteToken(tokenDup)
	})
}
