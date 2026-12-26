package handler_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ktrubilo9/tryout/internal/admin/handler"
	"github.com/ktrubilo9/tryout/internal/api/adminpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Every endpoint that saves settings reports the same kinds of failure with the
// same status.
func TestSettingsHTTPFailures(t *testing.T) {
	const domain = "app.example.local"
	endpoints := []struct {
		template adminHTTPCase
		message  string
	}{
		{adminHTTPCase{
			name: "server", handler: handler.HandleServerConfig, path: "/api/config/server", body: `{"proxy_port":8080}`,
			rpc: "SetServerConfig", rpcRequest: &adminpb.ServerConfig{ProxyPort: 8080},
		}, "Failed to set server config: "},
		{adminHTTPCase{
			name: "load balancer", handler: handler.HandleLoadBalancerConfig, path: "/api/config/lb", body: `{"strategy":"adaptive"}`,
			rpc: "SetLoadBalancer", rpcRequest: &adminpb.LoadBalancerConfig{Strategy: "adaptive"},
		}, "Failed to set load balancer config: "},
		{adminHTTPCase{
			name: "security assignment", handler: handler.HandleSecurityConfigUpdate, path: "/api/vhost/" + domain + "/security", body: `{"policy_id":"strict"}`,
			pathParam: "domain", pathValue: domain,
			rpc: "SetVirtualHostSecurityPolicy", rpcRequest: &adminpb.SetVirtualHostSecurityPolicyRequest{Domain: domain, PolicyId: "strict"},
		}, "Failed to update security config: "},
		{adminHTTPCase{
			name: "policy", handler: handler.HandlePolicyUpsert, path: "/api/security/policies/strict", body: `{}`,
			pathParam: "id", pathValue: "strict",
			rpc: "UpsertPolicy", rpcRequest: &adminpb.UpsertPolicyRequest{Policy: &adminpb.SecurityPolicy{Id: "strict"}},
		}, "Failed to upsert policy: "},
	}

	var cases []adminHTTPCase
	for _, endpoint := range endpoints {
		with := func(name string, change func(*adminHTTPCase)) {
			tc := endpoint.template
			tc.name += ": " + name
			tc.method = http.MethodPut
			change(&tc)
			cases = append(cases, tc)
		}
		with("saved", func(tc *adminHTTPCase) {
			tc.rpcResponse = &adminpb.BasicResponse{Success: true, Message: "saved"}
			tc.wantStatus, tc.wantJSON = http.StatusOK, `{"success":true,"message":"saved"}`
		})
		with("rejected", func(tc *adminHTTPCase) {
			tc.rpcResponse = &adminpb.BasicResponse{Error: "invalid value"}
			tc.wantStatus, tc.wantText = http.StatusBadRequest, endpoint.message+"invalid value"
		})
		with("not saved", func(tc *adminHTTPCase) {
			tc.rpcError = status.Error(codes.Internal, "could not persist configuration")
			tc.wantStatus, tc.wantText = http.StatusInternalServerError, endpoint.message+"could not persist configuration"
		})
		with("body too large", func(tc *adminHTTPCase) {
			tc.body, tc.bodyLimit = `{"padding":"`+strings.Repeat("x", 100)+`"}`, 50
			tc.rpc = ""
			tc.wantStatus, tc.wantText = http.StatusRequestEntityTooLarge, "Request body too large"
		})
	}
	cases = append(cases, adminHTTPCase{
		name: "security of unknown host", handler: handler.HandleSecurityConfigGet,
		method: http.MethodGet, path: "/api/vhost/" + domain + "/security", pathParam: "domain", pathValue: domain,
		rpc: "GetVirtualHostSecurity", rpcRequest: &adminpb.GetVirtualHostRequest{Domain: domain},
		rpcError:   status.Error(codes.NotFound, "virtual host not found"),
		wantStatus: http.StatusNotFound, wantText: "Failed to get security config: virtual host not found",
	})
	runAdminHTTPCases(t, cases)
}

func TestPolicyDeleteHTTP(t *testing.T) {
	request := func(name string, reply *adminpb.BasicResponse, err error, wantStatus int) adminHTTPCase {
		tc := adminHTTPCase{
			name: name, handler: handler.HandlePolicyDelete,
			method: http.MethodDelete, path: "/api/security/policies/strict", pathParam: "id", pathValue: "strict",
			rpc: "RemovePolicy", rpcRequest: &adminpb.RemovePolicyRequest{Id: "strict"},
			rpcResponse: reply, rpcError: err, wantStatus: wantStatus,
		}
		if err == nil && !reply.Success {
			tc.wantText = "Failed to remove policy: " + reply.Error
		}
		return tc
	}
	removed := request("removed", &adminpb.BasicResponse{Success: true, Message: "removed"}, nil, http.StatusOK)
	removed.wantJSON = `{"success":true,"message":"removed"}`
	notSaved := request("not saved", nil, status.Error(codes.Internal, "could not persist configuration"), http.StatusInternalServerError)
	notSaved.wantText = "Failed to remove policy: could not persist configuration"

	runAdminHTTPCases(t, []adminHTTPCase{
		removed,
		notSaved,
		request("unknown", &adminpb.BasicResponse{Error: "security policy does not exist in config: strict"}, nil, http.StatusNotFound),
		request("in use", &adminpb.BasicResponse{Error: "security policy is in use: strict is assigned to virtual host app.local"}, nil, http.StatusConflict),
		request("default", &adminpb.BasicResponse{Error: "the default security policy cannot be removed"}, nil, http.StatusBadRequest),
		{
			name: "missing id never calls RPC", handler: handler.HandlePolicyDelete,
			method: http.MethodDelete, path: "/api/security/policies",
			wantStatus: http.StatusBadRequest, wantText: "Missing policy id in path",
		},
	})
}
