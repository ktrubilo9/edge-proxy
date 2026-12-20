package handler

import "testing"

func TestPathRouteMatches(t *testing.T) {
	cases := []struct {
		reqPath   string
		routePath string
		want      bool
	}{
		{"/", "/", true},
		{"/anything", "/", true},
		{"/api", "/api", true},
		{"/api/users", "/api", true},
		{"/apiv2", "/api", false},
		{"/api/v2/users", "/api/v2", true},
	}
	for _, tc := range cases {
		if got := pathRouteMatches(tc.reqPath, tc.routePath); got != tc.want {
			t.Errorf("pathRouteMatches(%q, %q) = %v, want %v", tc.reqPath, tc.routePath, got, tc.want)
		}
	}
}
