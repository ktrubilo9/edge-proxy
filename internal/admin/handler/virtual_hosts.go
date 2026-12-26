package handler

import (
	"context"
	"net/http"
	"time"

	"github.com/ktrubilo9/tryout/internal/api/adminpb"
)

func HandleVhostsList(proxyClient adminpb.ProxyAdminClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()

		logRequest(r)

		resp, err := proxyClient.GetVirtualHosts(ctx, &adminpb.Empty{})
		if err != nil {
			respondAdminRPCError(w, "Failed to get virtual hosts", err)
			return
		}
		items := resp.VirtualHosts
		if items == nil {
			items = []*adminpb.VirtualHost{}
		}
		respondJSON(w, items)
	}
}

func HandleVhostGet(proxyClient adminpb.ProxyAdminClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		domain := r.PathValue("domain")
		if domain == "" {
			http.Error(w, "Missing domain in path", http.StatusBadRequest)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		logRequest(r)

		req := &adminpb.GetVirtualHostRequest{Domain: domain}
		resp, err := proxyClient.GetVirtualHost(ctx, req)
		if err != nil {
			respondAdminRPCError(w, "Failed to get virtual host", err)
			return
		}
		respondJSON(w, resp)
	}
}

func HandleVhostAdd(proxyClient adminpb.ProxyAdminClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		logRequest(r)

		var req adminpb.AddVirtualHostRequest
		if err := decodeAdminJSON(r.Body, &req); err != nil {
			respondAdminJSONError(w, err)
			return
		}

		resp, err := proxyClient.AddVirtualHost(ctx, &req)
		if err != nil {
			respondAdminRPCError(w, "Failed to add virtual host", err)
			return
		}
		if !resp.Success {
			status := clientErrorStatus(resp.Error)
			http.Error(w, "Failed to add virtual host: "+resp.Error, status)
			return
		}
		respondJSON(w, resp)
	}
}

func HandleVhostUpdate(proxyClient adminpb.ProxyAdminClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		domain := r.PathValue("domain")
		if domain == "" {
			http.Error(w, "Missing domain in path", http.StatusBadRequest)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		logRequest(r)

		var req adminpb.UpdateVirtualHostRequest
		if err := decodeAdminJSON(r.Body, &req); err != nil {
			respondAdminJSONError(w, err)
			return
		}
		req.Domain = domain

		resp, err := proxyClient.UpdateVirtualHost(ctx, &req)
		if err != nil {
			respondAdminRPCError(w, "Failed to update virtual host", err)
			return
		}
		if !resp.Success {
			status := clientErrorStatus(resp.Error)
			http.Error(w, "Failed to update virtual host: "+resp.Error, status)
			return
		}
		respondJSON(w, resp)
	}
}

func HandleVhostDelete(proxyClient adminpb.ProxyAdminClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		domain := r.PathValue("domain")
		if domain == "" {
			http.Error(w, "Missing domain in path", http.StatusBadRequest)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		logRequest(r)

		req := &adminpb.RemoveVirtualHostRequest{Domain: domain}
		resp, err := proxyClient.RemoveVirtualHost(ctx, req)
		if err != nil {
			respondAdminRPCError(w, "Failed to remove virtual host", err)
			return
		}
		if !resp.Success {
			status := clientErrorStatus(resp.Error)
			http.Error(w, "Failed to remove virtual host: "+resp.Error, status)
			return
		}
		respondJSON(w, resp)
	}
}

func HandleSecurityConfigGet(proxyClient adminpb.ProxyAdminClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		domain := r.PathValue("domain")
		if domain == "" {
			http.Error(w, "Missing domain in path", http.StatusBadRequest)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		logRequest(r)

		req := &adminpb.GetVirtualHostRequest{Domain: domain}
		resp, err := proxyClient.GetVirtualHostSecurity(ctx, req)
		if err != nil {
			respondAdminRPCError(w, "Failed to get security config", err)
			return
		}
		respondJSON(w, resp)
	}
}

func HandleSecurityConfigUpdate(proxyClient adminpb.ProxyAdminClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		domain := r.PathValue("domain")
		if domain == "" {
			http.Error(w, "Missing domain in path", http.StatusBadRequest)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		logRequest(r)

		var req adminpb.SetVirtualHostSecurityPolicyRequest
		if err := decodeAdminJSON(r.Body, &req); err != nil {
			respondAdminJSONError(w, err)
			return
		}
		req.Domain = domain

		resp, err := proxyClient.SetVirtualHostSecurityPolicy(ctx, &req)
		if err != nil {
			respondAdminRPCError(w, "Failed to update security config", err)
			return
		}
		if !resp.Success {
			status := clientErrorStatus(resp.Error)
			http.Error(w, "Failed to update security config: "+resp.Error, status)
			return
		}
		respondJSON(w, resp)
	}
}

func HandlePoliciesList(proxyClient adminpb.ProxyAdminClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		logRequest(r)

		resp, err := proxyClient.GetPolicies(ctx, &adminpb.Empty{})
		if err != nil {
			respondAdminRPCError(w, "Failed to get policies", err)
			return
		}
		respondJSON(w, resp.Policies)
	}
}

func HandlePolicyUpsert(proxyClient adminpb.ProxyAdminClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		logRequest(r)

		var policy adminpb.SecurityPolicy
		if err := decodeAdminJSON(r.Body, &policy); err != nil {
			respondAdminJSONError(w, err)
			return
		}
		if pathID := r.PathValue("id"); pathID != "" {
			policy.Id = pathID
		}

		resp, err := proxyClient.UpsertPolicy(ctx, &adminpb.UpsertPolicyRequest{Policy: &policy})
		if err != nil {
			respondAdminRPCError(w, "Failed to upsert policy", err)
			return
		}
		if !resp.Success {
			status := clientErrorStatus(resp.Error)
			http.Error(w, "Failed to upsert policy: "+resp.Error, status)
			return
		}
		respondJSON(w, resp)
	}
}

func HandlePolicyDelete(proxyClient adminpb.ProxyAdminClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if id == "" {
			http.Error(w, "Missing policy id in path", http.StatusBadRequest)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		logRequest(r)

		resp, err := proxyClient.RemovePolicy(ctx, &adminpb.RemovePolicyRequest{Id: id})
		if err != nil {
			respondAdminRPCError(w, "Failed to remove policy", err)
			return
		}
		if !resp.Success {
			http.Error(w, "Failed to remove policy: "+resp.Error, clientErrorStatus(resp.Error))
			return
		}
		respondJSON(w, resp)
	}
}
