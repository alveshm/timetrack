package auth

import "testing"

func TestSafeReturnTo(t *testing.T) {
	cases := map[string]string{
		"":                       "/",
		"/":                      "/",
		"/semana?d=2026-12-01":   "/semana?d=2026-12-01",
		"https://mal.example":    "/",
		"//mal.example":          "/",
		"/\\mal.example":         "/",
		"semana":                 "/",
		"/api/v1/auth/login":     "/",
		"/ok\r\nSet-Cookie: x=1": "/",
	}
	for in, want := range cases {
		if got := safeReturnTo(in); got != want {
			t.Errorf("safeReturnTo(%q) = %q, esperava %q", in, got, want)
		}
	}
}

func TestRoleFromClaims(t *testing.T) {
	cases := []struct {
		roles []string
		want  string
	}{
		{nil, ""},
		{[]string{"User"}, RoleMember},
		{[]string{"Manager"}, RoleManager},
		{[]string{"manager", "ADMIN"}, RoleAdmin},
	}
	for _, c := range cases {
		if got := RoleFromClaims(c.roles); got != c.want {
			t.Errorf("RoleFromClaims(%v) = %q, esperava %q", c.roles, got, c.want)
		}
	}
}

func TestIsProtected(t *testing.T) {
	cases := map[string]bool{
		"/api/v1/me":               true,
		"/api/v1/time-entries":     true,
		"/api/v1/health":           false,
		"/api/v1/version":          false,
		"/api/v1/openapi.json":     false,
		"/api/v1/auth/login":       false,
		"/api/v1/webhooks/msgraph": false,
		"/healthz":                 false,
		"/":                        false,
	}
	for path, want := range cases {
		if got := isProtected(path); got != want {
			t.Errorf("isProtected(%q) = %v, esperava %v", path, got, want)
		}
	}
}
