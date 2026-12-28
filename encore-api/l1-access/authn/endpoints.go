package authn

import (
	"encore.app/internal/authcore"
	"net/http"
)

func serveAuthentication(w http.ResponseWriter, r *http.Request) {
	runtime, e := authcore.Load()
	if e != nil {
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "authentication unavailable", http.StatusServiceUnavailable)
		return
	}
	(&authcore.HTTP{Runtime: runtime}).ServeHTTP(w, r)
}

// Authentication is public only at the transport boundary. Each operation
// verifies its own one-time proof or human session before performing any action.
// Raw endpoints keep cookie redirects and response envelopes in one edge adapter.
//
//encore:api public raw sensitive path=/api/v1/auth/*path
func Authentication(w http.ResponseWriter, r *http.Request) { serveAuthentication(w, r) }

//encore:api public raw sensitive method=POST path=/api/v1/login
func PasswordLogin(w http.ResponseWriter, r *http.Request) { serveAuthentication(w, r) }

//encore:api public raw sensitive method=GET path=/api/v1/user/detail
func UserDetail(w http.ResponseWriter, r *http.Request) { serveAuthentication(w, r) }

//encore:api public raw sensitive method=GET path=/api/v1/user/logout
func Logout(w http.ResponseWriter, r *http.Request) { serveAuthentication(w, r) }

//encore:api public raw sensitive method=GET path=/api/v1/user/refresh
func Refresh(w http.ResponseWriter, r *http.Request) { serveAuthentication(w, r) }

//encore:api public raw sensitive method=GET path=/api/v1/tenant/setup-state
func SetupState(w http.ResponseWriter, r *http.Request) { serveAuthentication(w, r) }

//encore:api public raw sensitive method=GET path=/api/v1/tenant/has-admin
func HasAdmin(w http.ResponseWriter, r *http.Request) { serveAuthentication(w, r) }

//encore:api public raw sensitive method=POST path=/api/v1/tenant/super-admin/init
func InitializeAdmin(w http.ResponseWriter, r *http.Request) { serveAuthentication(w, r) }

//encore:api public raw sensitive method=POST path=/api/v1/tenant/email/register
func EmailSignup(w http.ResponseWriter, r *http.Request) { serveAuthentication(w, r) }

//encore:api public raw sensitive method=POST path=/api/v1/user/transform
func DelegateUser(w http.ResponseWriter, r *http.Request) { serveAuthentication(w, r) }

//encore:api public raw sensitive method=GET path=/api/v1/verification/code
func VerificationCode(w http.ResponseWriter, r *http.Request) { serveAuthentication(w, r) }

//encore:api public raw sensitive method=POST path=/api/v1/reset/password
func ResetPassword(w http.ResponseWriter, r *http.Request) { serveAuthentication(w, r) }

//encore:api public raw sensitive method=POST path=/api/v1/board/user/update
func UpdateProfile(w http.ResponseWriter, r *http.Request) { serveAuthentication(w, r) }

//encore:api public raw sensitive method=POST path=/api/v1/board/user/update/password
func ChangePassword(w http.ResponseWriter, r *http.Request) { serveAuthentication(w, r) }
