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

// Route target affinity: singleton global configuration for multi-target
// session affinity, merged as the TargetAffinity top-level block of the
// exported ai_route.data (see design-docs api-define/route-target-affinity.md).
package target_affinity

import (
	"net/http"

	"github.com/rainway-ai-gateway/ai-gateway-api/lib/validate"
	"github.com/rainway-ai-gateway/ai-gateway-api/lib/xreq"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/iauth"
	"github.com/rainway-ai-gateway/ai-gateway-api/model/shared"
	"github.com/rainway-ai-gateway/ai-gateway-api/stateful/container"
)

var Endpoints = []*xreq.Endpoint{
	TargetAffinityGetRoute,
	TargetAffinityUpdateRoute,
}

var TargetAffinityGetRoute = &xreq.Endpoint{
	Path:       "/route-target-affinity",
	Method:     http.MethodGet,
	Handler:    xreq.Convert(TargetAffinityGetAction),
	Authorizer: iauth.FA(iauth.FeatureRoute, iauth.ActionRead),
}

var TargetAffinityUpdateRoute = &xreq.Endpoint{
	Path:       "/route-target-affinity",
	Method:     http.MethodPut,
	Handler:    xreq.Convert(TargetAffinityUpdateAction),
	Authorizer: iauth.FA(iauth.FeatureRoute, iauth.ActionUpdate),
}

// TargetAffinityGetAction returns the singleton affinity config. An empty
// table yields the documented defaults (enabled=false, type=api_key,
// ttl=600s, failover_reselect=true), never 404.
func TargetAffinityGetAction(req *http.Request) (interface{}, error) {
	return container.TargetAffinityManager.Get(req.Context())
}

// TargetAffinityUpdateAction upserts the singleton affinity config in a
// single transaction and returns the updated config (same shape as GET,
// defaults filled). A PUT rejected by validation records a failed audit and
// leaves the stored config unchanged.
func TargetAffinityUpdateAction(req *http.Request) (interface{}, error) {
	param := &shared.TargetAffinityParam{}
	if err := xreq.BindJSON(req, param); err != nil {
		return nil, err
	}

	if err := validate.TargetAffinity(param); err != nil {
		// Record the rejected write for audit. The before snapshot is read
		// from storage, so the audit never depends on the request body
		// (issue #155 discipline).
		container.TargetAffinityManager.RecordSetFailure(req.Context(), param, err)
		return nil, err
	}

	return container.TargetAffinityManager.Set(req.Context(), param)
}
