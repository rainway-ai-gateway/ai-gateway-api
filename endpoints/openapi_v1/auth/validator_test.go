// Copyright(c) 2026 The Rainway AI Gateway (壬远AI网关) Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib"
	"github.com/stretchr/testify/assert"
)

func TestTokenCreateParamValidate(t *testing.T) {
	cases := []struct {
		name    string
		param   *TokenCreateParam
		wantErr bool
	}{
		{
			name:    "valid",
			param:   &TokenCreateParam{Name: lib.PString("token_1"), Scope: lib.PString("System")},
			wantErr: false,
		},
		{
			name:    "valid system readonly scope",
			param:   &TokenCreateParam{Name: lib.PString("token_1"), Scope: lib.PString("SystemReadonly")},
			wantErr: false,
		},
		{
			name:    "valid support scope",
			param:   &TokenCreateParam{Name: lib.PString("token_1"), Scope: lib.PString("Support")},
			wantErr: false,
		},
		{
			name:    "invalid token name",
			param:   &TokenCreateParam{Name: lib.PString("-token"), Scope: lib.PString("System")},
			wantErr: true,
		},
		{
			name:    "invalid scope",
			param:   &TokenCreateParam{Name: lib.PString("token_1"), Scope: lib.PString("Other")},
			wantErr: true,
		},
		{
			name:    "empty scope",
			param:   &TokenCreateParam{Name: lib.PString("token_1"), Scope: lib.PString("")},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.param.Validate()
			if tc.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestNewTokenCreateParamBindJSON(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantErr bool
	}{
		{
			name:    "system scope",
			body:    `{"name":"token_1","scope":"System"}`,
			wantErr: false,
		},
		{
			name:    "system readonly scope",
			body:    `{"name":"token_1","scope":"SystemReadonly"}`,
			wantErr: false,
		},
		{
			name:    "support scope",
			body:    `{"name":"token_1","scope":"Support"}`,
			wantErr: false,
		},
		{
			name:    "unsupported scope",
			body:    `{"name":"token_1","scope":"Product"}`,
			wantErr: true,
		},
		{
			name:    "missing scope",
			body:    `{"name":"token_1"}`,
			wantErr: true,
		},
		{
			name:    "null scope",
			body:    `{"name":"token_1","scope":null}`,
			wantErr: true,
		},
		{
			name:    "empty scope",
			body:    `{"name":"token_1","scope":""}`,
			wantErr: true,
		},
		{
			name:    "missing name",
			body:    `{"scope":"SystemReadonly"}`,
			wantErr: true,
		},
		{
			name:    "invalid token name",
			body:    `{"name":"-token","scope":"SystemReadonly"}`,
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/open-api/v1/auth/tokens", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			param, err := newTokenCreateParam(req)
			if tc.wantErr {
				assert.Error(t, err)
			} else if assert.NoError(t, err) {
				assert.NotNil(t, param.Scope)
			}
		})
	}
}

func TestUserCreateParamValidate(t *testing.T) {
	cases := []struct {
		name    string
		param   *UserCreateParam
		wantErr bool
	}{
		{
			name:    "valid",
			param:   &UserCreateParam{UserName: lib.PString("user1"), Password: lib.PString("Password123"), Role: lib.PString("system_admin")},
			wantErr: false,
		},
		{
			name:    "valid readonly",
			param:   &UserCreateParam{UserName: lib.PString("user1"), Password: lib.PString("Password123"), Role: lib.PString("system_admin_readonly")},
			wantErr: false,
		},
		{
			name:    "reserved user name",
			param:   &UserCreateParam{UserName: lib.PString("admin"), Password: lib.PString("Password123"), Role: lib.PString("system_admin")},
			wantErr: true,
		},
		{
			name:    "password too short",
			param:   &UserCreateParam{UserName: lib.PString("user1"), Password: lib.PString("short1"), Role: lib.PString("system_admin")},
			wantErr: true,
		},
		{
			name:    "password equals user name",
			param:   &UserCreateParam{UserName: lib.PString("user1"), Password: lib.PString("user1"), Role: lib.PString("system_admin")},
			wantErr: true,
		},
		{
			name:    "invalid role",
			param:   &UserCreateParam{UserName: lib.PString("user1"), Password: lib.PString("Password123"), Role: lib.PString("other")},
			wantErr: true,
		},
		{
			name:    "role missing",
			param:   &UserCreateParam{UserName: lib.PString("user1"), Password: lib.PString("Password123")},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.param.Validate()
			if tc.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestUserUpdateRoleParamValidate(t *testing.T) {
	cases := []struct {
		name    string
		param   *UserUpdateRoleParam
		wantErr bool
	}{
		{
			name:    "valid",
			param:   &UserUpdateRoleParam{UserName: lib.PString("user1"), Role: lib.PString("system_admin_readonly")},
			wantErr: false,
		},
		{
			name:    "reserved user name is allowed",
			param:   &UserUpdateRoleParam{UserName: lib.PString("admin"), Role: lib.PString("system_admin")},
			wantErr: false,
		},
		{
			name:    "invalid user name",
			param:   &UserUpdateRoleParam{UserName: lib.PString("-user"), Role: lib.PString("system_admin")},
			wantErr: true,
		},
		{
			name:    "invalid role",
			param:   &UserUpdateRoleParam{UserName: lib.PString("user1"), Role: lib.PString("other")},
			wantErr: true,
		},
		{
			name:    "role missing",
			param:   &UserUpdateRoleParam{UserName: lib.PString("user1")},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.param.Validate()
			if tc.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestUserUpdatePasswordParamValidate(t *testing.T) {
	cases := []struct {
		name    string
		param   *UserUpdatePasswordParam
		wantErr bool
	}{
		{
			name:    "valid",
			param:   &UserUpdatePasswordParam{UserName: lib.PString("user1"), Password: lib.PString("NewPass123")},
			wantErr: false,
		},
		{
			name:    "reserved user name is allowed",
			param:   &UserUpdatePasswordParam{UserName: lib.PString("admin"), Password: lib.PString("NewPass123")},
			wantErr: false,
		},
		{
			name:    "invalid user name",
			param:   &UserUpdatePasswordParam{UserName: lib.PString("-user"), Password: lib.PString("NewPass123")},
			wantErr: true,
		},
		{
			name:    "password too short",
			param:   &UserUpdatePasswordParam{UserName: lib.PString("user1"), Password: lib.PString("short")},
			wantErr: true,
		},
		{
			name:    "password equals user name",
			param:   &UserUpdatePasswordParam{UserName: lib.PString("user1"), Password: lib.PString("user1")},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.param.Validate()
			if tc.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestUserNameParamValidate(t *testing.T) {
	cases := []struct {
		name    string
		param   *UserNameParam
		wantErr bool
	}{
		{
			name:    "valid",
			param:   &UserNameParam{UserName: lib.PString("user1")},
			wantErr: false,
		},
		{
			name:    "reserved name is a valid reference",
			param:   &UserNameParam{UserName: lib.PString("admin")},
			wantErr: false,
		},
		{
			// issue #308: the storage comparison is PAD SPACE insensitive,
			// so "u " would match the real user "u" without this check.
			name:    "trailing space",
			param:   &UserNameParam{UserName: lib.PString("u ")},
			wantErr: true,
		},
		{
			name:    "leading space",
			param:   &UserNameParam{UserName: lib.PString(" u")},
			wantErr: true,
		},
		{
			name:    "out-of-charset character",
			param:   &UserNameParam{UserName: lib.PString("u+1")},
			wantErr: true,
		},
		{
			name:    "edge dot",
			param:   &UserNameParam{UserName: lib.PString(".user")},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.param.Validate()
			if tc.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestTokenNameParamValidate(t *testing.T) {
	cases := []struct {
		name    string
		param   *TokenNameParam
		wantErr bool
	}{
		{
			name:    "valid",
			param:   &TokenNameParam{TokenName: lib.PString("token_1")},
			wantErr: false,
		},
		{
			name:    "reserved name is a valid reference",
			param:   &TokenNameParam{TokenName: lib.PString("default")},
			wantErr: false,
		},
		{
			// issue #308: the storage comparison is PAD SPACE insensitive,
			// so "t " would match the real token "t" without this check.
			name:    "trailing space",
			param:   &TokenNameParam{TokenName: lib.PString("t ")},
			wantErr: true,
		},
		{
			name:    "leading space",
			param:   &TokenNameParam{TokenName: lib.PString(" t")},
			wantErr: true,
		},
		{
			name:    "out-of-charset character",
			param:   &TokenNameParam{TokenName: lib.PString("t+1")},
			wantErr: true,
		},
		{
			name:    "edge dash",
			param:   &TokenNameParam{TokenName: lib.PString("-token")},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.param.Validate()
			if tc.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
